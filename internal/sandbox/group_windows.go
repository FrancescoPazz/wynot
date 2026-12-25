package sandbox

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

var (
	kernel32         = syscall.NewLazyDLL("kernel32.dll")
	createJob        = kernel32.NewProc("CreateJobObjectW")
	setJobInfo       = kernel32.NewProc("SetInformationJobObject")
	assignToJob      = kernel32.NewProc("AssignProcessToJobObject")
	terminateJob     = kernel32.NewProc("TerminateJobObject")
	firstThread      = kernel32.NewProc("Thread32First")
	nextThread       = kernel32.NewProc("Thread32Next")
	openThread       = kernel32.NewProc("OpenThread")
	resumeThreadProc = kernel32.NewProc("ResumeThread")
)

// group is a command and everything it starts, so that all of it can be
// stopped. Windows calls it a job. If wynot dies, Windows stops the job too.
type group struct {
	cmd *exec.Cmd
	job syscall.Handle
}

func newGroup(cmd *exec.Cmd) (*group, error) {
	job, _, err := createJob.Call(0, 0)
	if job == 0 {
		return nil, err
	}
	g := &group{cmd, syscall.Handle(job)}
	// JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	var limits struct {
		_     [2]int64
		flags uint32
		_     [2]uintptr
		_     uint32
		_     uintptr
		_     [2]uint32
		_     [6]uint64
		_     [4]uintptr
	}
	const (
		extendedLimits        = 9
		dieOnUnhandledFailure = 0x400  // no dialog that waits for somebody to close it
		killOnClose           = 0x2000 // JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	)
	limits.flags = killOnClose | dieOnUnhandledFailure
	if ok, _, err := setJobInfo.Call(job, extendedLimits, uintptr(unsafe.Pointer(&limits)), unsafe.Sizeof(limits)); ok == 0 {
		g.close()
		return nil, err
	}
	const suspended = 4 // CREATE_SUSPENDED
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP | suspended}
	if ext := strings.ToLower(filepath.Ext(cmd.Path)); ext == ".bat" || ext == ".cmd" {
		cmd.SysProcAttr.CmdLine = `cmd /d /e:on /v:off /s /c "` + batchLine(cmd.Path, cmd.Args[1:]) + `"`
		cmd.Path = filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
	}
	return g, nil
}

// start puts the command into the job before it runs its first instruction, so
// that nothing it starts can be left out.
func (g *group) start() error {
	if err := g.cmd.Start(); err != nil {
		return err
	}
	err := g.adopt(uint32(g.cmd.Process.Pid))
	if err != nil {
		g.cmd.Process.Kill()
		g.cmd.Wait()
	}
	return err
}

func (g *group) adopt(pid uint32) error {
	const setQuota = 0x100 // PROCESS_SET_QUOTA
	p, err := syscall.OpenProcess(setQuota|syscall.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(p)
	if ok, _, err := assignToJob.Call(uintptr(g.job), uintptr(p)); ok == 0 {
		return err
	}
	return resume(pid)
}

// resume lets a process that was created suspended run.
func resume(pid uint32) error {
	all, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(all)
	// THREADENTRY32
	var e struct {
		size, _, thread, process uint32
		_                        [3]uint32
	}
	e.size = uint32(unsafe.Sizeof(e))
	err = syscall.ESRCH
	for ok, _, _ := firstThread.Call(uintptr(all), uintptr(unsafe.Pointer(&e))); ok != 0; ok, _, _ = nextThread.Call(uintptr(all), uintptr(unsafe.Pointer(&e))) {
		if e.process != pid {
			continue
		}
		const suspendResume = 2 // THREAD_SUSPEND_RESUME
		t, _, callErr := openThread.Call(suspendResume, 0, uintptr(e.thread))
		if t == 0 {
			return callErr
		}
		n, _, callErr := resumeThreadProc.Call(t)
		syscall.CloseHandle(syscall.Handle(t))
		if uint32(n) == ^uint32(0) {
			return callErr
		}
		err = nil
	}
	return err
}

// kill stops everything. Files can stay in use for a few milliseconds longer.
func (g *group) kill() error {
	ok, _, err := terminateJob.Call(uintptr(g.job), 1)
	g.cmd.Process.Kill() // in case it did not get into the job yet
	if ok == 0 {
		return err
	}
	return nil
}

func (g *group) close() { syscall.CloseHandle(g.job) }

// batchLine builds the command line for a batch file. It is read by cmd, which
// has rules of its own: outside quotes & and | start another command, and
// %NAME% is replaced even inside them.
func batchLine(script string, args []string) string {
	// The value of %cd:~,% is always empty, so what is left is a plain %. A quote
	// becomes two, as programs built with Microsoft's compiler expect.
	safe := strings.NewReplacer(`"`, `""`, "%", "%%cd:~,%")
	line := `"` + safe.Replace(script) + `"`
	for _, a := range args {
		if a != "" && !strings.ContainsAny(a, " \t\"&|<>^%()!'`,;=") {
			line += " " + a
			continue
		}
		slashes := len(a) - len(strings.TrimRight(a, `\`)) // they would escape the quote
		line += ` "` + safe.Replace(a) + strings.Repeat(`\`, slashes) + `"`
	}
	return line
}
