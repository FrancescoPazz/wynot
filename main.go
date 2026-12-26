//go:build unix || windows

// Command wynot finds the change that broke a command that used to work.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime/debug"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/FrancescoPazz/wynot/internal/gitx"
	"github.com/FrancescoPazz/wynot/internal/shell"
	"github.com/FrancescoPazz/wynot/internal/store"
	"github.com/FrancescoPazz/wynot/internal/ui"
)

var version = "" // set by the release build

const usage = `wynot finds the change that broke a command that used to work.

  wynot <command>      run it and, if it fails, find what broke it
  wynot                explain the last command that failed (needs the shell hook)
  wynot undo           take back the change that was just found; again to redo
  wynot log            show the commands wynot knows about in this project
  wynot init <shell>   print the hook for zsh, bash, fish or powershell
  wynot forget [--all] delete what wynot remembers about this project, or all of it

Options, before the command:
  --good <commit>      a version you know works (default: found automatically)
  --keep <path>        leave this file as it is now, for example a new test
  --max-runs <n>       stop after this many runs (default 200)
  --timeout <time>     give up on a single run after this long, for example 2m
  --allow-changes      go on if the command changes installed packages
  --yes                do not ask, even if the command looks risky to repeat
  --json               print the result as JSON on standard output

Every attempt happens in a throwaway copy of your project. If installed packages or other
ignored files are too large to copy, they are linked: wynot stops if the command changes them.
`

type list []string

func (l *list) String() string     { return strings.Join(*l, ",") }
func (l *list) Set(s string) error { *l = append(*l, s); return nil }

type options struct {
	good    string
	keep    list
	maxRuns int
	timeout time.Duration
	yes     bool
	json    bool
	allow   bool
}

func main() {
	code, err := run(os.Args[1:])
	if err != nil {
		if !errors.Is(err, context.Canceled) {
			p := ui.NewPrinter(os.Stderr)
			fmt.Fprintf(os.Stderr, "%s %v\n", p.Red("wynot:"), err)
		}
		if code == 0 {
			code = 1
		}
	}
	os.Exit(code)
}

func run(args []string) (int, error) {
	if len(args) > 0 {
		switch args[0] {
		case "hook":
			return 0, hook(args[1:])
		case "record":
			return 0, record(args[1:])
		}
	}

	var o options
	fs := flag.NewFlagSet("wynot", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&o.good, "good", "", "")
	fs.Var(&o.keep, "keep", "")
	fs.IntVar(&o.maxRuns, "max-runs", 200, "")
	fs.DurationVar(&o.timeout, "timeout", 0, "")
	fs.BoolVar(&o.yes, "yes", false, "")
	fs.BoolVar(&o.yes, "y", false, "")
	fs.BoolVar(&o.json, "json", false, "")
	fs.BoolVar(&o.allow, "allow-changes", false, "")
	showVersion := fs.Bool("version", false, "")
	err := fs.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Print(usage)
		return 0, nil
	}
	if err != nil {
		return 2, fmt.Errorf("%v (see wynot --help)", err)
	}
	if o.maxRuns < 2 {
		return 2, errors.New("--max-runs must be at least 2")
	}
	if *showVersion {
		fmt.Println("wynot", versionString())
		return 0, nil
	}
	rest := fs.Args()
	// "wynot -- log" runs a program called log.
	explicit := slices.Contains(args[:len(args)-len(rest)], "--")

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()

	if !explicit {
		if len(rest) == 0 {
			return explain(ctx, o)
		}
		switch rest[0] {
		case "help":
			fmt.Print(usage)
			return 0, nil
		case "init":
			return 0, initShell(rest[1:])
		case "undo":
			if len(rest) == 1 {
				return 0, undo()
			}
		case "log":
			if len(rest) == 1 {
				return 0, showLog()
			}
		case "forget":
			return 0, forget(rest[1:])
		}
	}
	if len(rest) == 0 {
		return 2, errors.New("no command given (see wynot --help)")
	}
	return runCommand(ctx, o, rest)
}

func versionString() string {
	if version != "" {
		return version
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return strings.TrimPrefix(bi.Main.Version, "v")
	}
	return "dev"
}

func initShell(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: wynot init zsh|bash|fish|powershell")
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	s, ok := shell.Script(args[0], self)
	if !ok {
		return fmt.Errorf("no hook for %q: zsh, bash, fish and powershell are supported", args[0])
	}
	fmt.Print(s)
	return nil
}

func showLog() error {
	r, err := here()
	if err != nil {
		return err
	}
	p := ui.NewPrinter(os.Stdout)
	proj := store.Peek(r.Root)
	if len(proj.Entries) == 0 {
		p.Line("Nothing yet. Run something with %s, or set up the shell hook with %s.", p.Cyan("wynot <command>"), p.Cyan("wynot init"))
		return nil
	}
	var es []*store.Entry
	for _, e := range proj.Entries {
		es = append(es, e)
	}
	slices.SortFunc(es, func(a, b *store.Entry) int { return b.LastAt.Compare(a.LastAt) })
	now := time.Now()
	for _, e := range es {
		mark, when := p.Green(ui.Check), "worked "+ui.Ago(e.GoodAt, now)
		if e.Failing {
			mark, when = p.Red(ui.Cross), "broke "+ui.Ago(e.BrokeAt, now)
			if e.Good != "" {
				when += ", worked " + ui.Ago(e.GoodAt, now)
			} else {
				when += ", never seen working"
			}
		}
		where := ""
		if e.Dir != "." {
			where = p.Dim(" in " + e.Dir)
		}
		p.Line("%s %s%s  %s", mark, p.Bold(e.Command), where, p.Dim(when))
	}
	return nil
}

func forget(args []string) error {
	p := ui.NewPrinter(os.Stderr)
	if slices.Contains(args, "--all") {
		if err := store.ForgetAll(); err != nil {
			return err
		}
		p.Line("Forgot everything.")
		return nil
	}
	if len(args) > 0 {
		return errors.New("usage: wynot forget [--all]")
	}
	r, err := here()
	if err != nil {
		return err
	}
	if err := store.Peek(r.Root).Forget(); err != nil {
		return err
	}
	p.Line("Forgot everything about %s.", r.Root)
	return nil
}

func here() (*gitx.Repo, error) {
	wd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	return gitx.Find(wd)
}
