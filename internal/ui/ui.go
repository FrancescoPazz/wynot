//go:build unix

// Package ui prints progress and results for people. Everything goes to
// standard error, so that the output of the command itself stays clean.
package ui

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf8"
	"unsafe"

	"github.com/FrancescoPazz/wynot/internal/ddmin"
)

// Printer writes styled text.
type Printer struct {
	W     io.Writer
	Live  bool // a terminal that can redraw a line
	Color bool
	Width int
}

// NewPrinter inspects a file to decide how to write to it.
func NewPrinter(f *os.File) *Printer {
	p := &Printer{W: f, Width: 80}
	if w := termWidth(f); w > 0 {
		p.Width = w
		p.Live = os.Getenv("TERM") != "dumb"
	}
	p.Color = p.Live
	if os.Getenv("NO_COLOR") != "" {
		p.Color = false
	} else if v := os.Getenv("FORCE_COLOR"); v != "" && v != "0" {
		p.Color = true
	}
	return p
}

// termWidth returns 0 when f is not a terminal.
func termWidth(f *os.File) int {
	var ws struct{ Row, Col, X, Y uint16 }
	_, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), uintptr(syscall.TIOCGWINSZ), uintptr(unsafe.Pointer(&ws)))
	if e != 0 {
		return 0
	}
	if ws.Col == 0 {
		return 80
	}
	return int(ws.Col)
}

// IsTerminal reports whether f is a terminal.
func IsTerminal(f *os.File) bool { return termWidth(f) > 0 }

func (p *Printer) style(code, s string) string {
	if !p.Color || s == "" {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

// Styles used throughout.
func (p *Printer) Bold(s string) string   { return p.style("1", s) }
func (p *Printer) Dim(s string) string    { return p.style("2", s) }
func (p *Printer) Red(s string) string    { return p.style("31", s) }
func (p *Printer) Green(s string) string  { return p.style("32", s) }
func (p *Printer) Yellow(s string) string { return p.style("33", s) }
func (p *Printer) Cyan(s string) string   { return p.style("36", s) }

// Line prints an indented line.
func (p *Printer) Line(format string, args ...any) {
	fmt.Fprintf(p.W, "  "+format+"\n", args...)
}

// Gap prints an empty line.
func (p *Printer) Gap() { fmt.Fprintln(p.W) }

// Progress implements hunt.Reporter.
type Progress struct {
	*Printer
	mu     sync.Mutex
	stop   chan struct{}
	wait   sync.WaitGroup
	wasted int // runs since the last printed line that led nowhere
}

var frames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

func (p *Progress) begin(text string) {
	if !p.Live {
		return
	}
	stop := make(chan struct{})
	p.stop = stop
	p.wait.Go(func() {
		t := time.NewTicker(90 * time.Millisecond)
		defer t.Stop()
		for i := 0; ; i++ {
			fmt.Fprintf(p.W, "\r\x1b[2K  %s %s", p.Cyan(frames[i%len(frames)]), text)
			select {
			case <-stop:
				fmt.Fprint(p.W, "\r\x1b[2K")
				return
			case <-t.C:
			}
		}
	})
}

// Stop clears a running spinner, for example after Ctrl-C.
func (p *Progress) Stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stop != nil {
		close(p.stop)
		p.stop = nil
		p.wait.Wait()
	}
}

// Flush mentions the runs that were not worth a line of their own.
func (p *Progress) Flush() {
	p.Stop()
	if p.wasted > 0 {
		p.Line("%s", p.Dim("  "+Plural(p.wasted, "attempt")+" ran into other errors, which proves nothing"))
	}
	p.wasted = 0
}

// Trying implements hunt.Reporter.
func (p *Progress) Trying(what string) func(bool, time.Duration) {
	room := max(p.Width-22, 20)
	what = truncate(what, min(room, 56))
	p.Flush()
	p.begin(what)
	return func(passed bool, took time.Duration) {
		p.Stop()
		mark, word := p.Red("✗"), p.Red("fails     ")
		if passed {
			mark, word = p.Green("✓"), p.Green("works     ")
		}
		pad := strings.Repeat(" ", max(min(room, 56)-utf8.RuneCountInString(what), 0))
		p.Line("%s %s%s  %s  %s", mark, what, pad, word, p.Dim(seconds(took)))
	}
}

// Say implements hunt.Reporter.
func (p *Progress) Say(text string) {
	p.Flush()
	p.Gap()
	p.Line("%s", text)
	p.Gap()
}

const (
	maxCells = 24
	textCol  = 30 // so that verdicts line up with those of Trying
)

// Undoing implements hunt.Reporter. The strip has one cell per change: filled
// if it is undone in this run, hollow if still under suspicion, a dot if cleared.
func (p *Progress) Undoing(total int, suspects, undone []int, what string) func(ddmin.Outcome, time.Duration) {
	cells := min(total, maxCells)
	level := make([]int, cells)
	for _, i := range suspects {
		level[i*cells/total] = max(level[i*cells/total], 1)
	}
	for _, i := range undone {
		level[i*cells/total] = 2
	}
	var strip strings.Builder
	for _, l := range level {
		strip.WriteString([]string{p.Dim("·"), "□", p.Cyan("■")}[l])
	}
	text := truncate("without "+what, textCol)
	text += strings.Repeat(" ", textCol-utf8.RuneCountInString(text))
	row := text + "  " + strip.String() + strings.Repeat(" ", maxCells-cells)
	p.begin(row)
	return func(o ddmin.Outcome, took time.Duration) {
		p.Stop()
		var mark, word string
		switch o {
		case ddmin.Other:
			p.wasted++
			return
		case ddmin.Same:
			mark, word = p.Red("✗"), p.Red("same error")
		case ddmin.Passes:
			mark, word = p.Green("✓"), p.Green("works     ")
		}
		p.Flush()
		p.Line("%s %s  %s  %s", mark, row, word, p.Dim(seconds(took)))
	}
}

func seconds(d time.Duration) string {
	if d < 10*time.Second {
		return fmt.Sprintf("%.1fs", d.Seconds())
	}
	return d.Round(time.Second).String()
}

func truncate(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}

// Ago describes a moment the way people do.
func Ago(t, now time.Time) string {
	d := now.Sub(t)
	days := int(midnight(now).Sub(midnight(t)).Hours()+12) / 24
	switch {
	case d < 45*time.Second:
		return "just now"
	case d < 90*time.Second:
		return "a minute ago"
	case d < time.Hour:
		return fmt.Sprintf("%d minutes ago", int(d.Minutes()+0.5))
	case days == 0:
		return "today at " + t.Format("15:04")
	case days == 1:
		return "yesterday at " + t.Format("15:04")
	case days < 7:
		return fmt.Sprintf("%d days ago", days)
	case days < 14:
		return "last week"
	case t.Year() == now.Year():
		return "on " + t.Format("2 January")
	}
	return "on " + t.Format("2 January 2006")
}

func midnight(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

// Plural counts things: "1 file", "3 files".
func Plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}
