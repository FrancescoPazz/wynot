package ui

import (
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
)

// Tests have no console of their own, so this one runs itself again in a hidden one.
func TestConsole(t *testing.T) {
	if os.Getenv("WYNOT_TEST_CONSOLE") == "" {
		cmd := exec.Command(os.Args[0], "-test.run=^TestConsole$", "-test.v")
		cmd.Env = append(os.Environ(), "WYNOT_TEST_CONSOLE=1", "TERM=", "NO_COLOR=", "FORCE_COLOR=")
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000} // CREATE_NO_WINDOW
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "PASS: TestConsole") {
			t.Fatalf("%v\n%s", err, out)
		}
		return
	}
	out, err := os.OpenFile("CONOUT$", os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	in, err := os.OpenFile("CONIN$", os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	p := NewPrinter(out)
	if !p.Live || !p.Color || p.Width < 40 || !IsTerminal(in) || !IsTerminal(out) {
		t.Errorf("a console was not recognised: %+v", p)
	}
	var mode uint32
	if err := syscall.GetConsoleMode(syscall.Handle(out.Fd()), &mode); err != nil || mode&4 == 0 {
		t.Errorf("colors would be printed as text: mode %#x, %v", mode, err)
	}
	if IsTerminal(os.Stdout) || NewPrinter(os.Stdout).Live {
		t.Error("a pipe is not a console")
	}
}

// The fonts that Windows consoles use do not have every symbol.
func TestSymbolsAreInTheFonts(t *testing.T) {
	const missing = "✓✗↯⠋"
	if s := Check + Cross + Hint + strings.Join(frames, ""); strings.ContainsAny(s, missing) {
		t.Errorf("%q", s)
	}
}
