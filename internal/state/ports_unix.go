//go:build unix

package state

import (
	"context"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"time"
)

func listening(set map[int]bool) {
	if runtime.GOOS == "linux" {
		for _, f := range []string{"/proc/net/tcp", "/proc/net/tcp6"} {
			b, _ := os.ReadFile(f)
			parseProcNet(string(b), set)
		}
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, "netstat", "-an", "-p", "tcp").Output()
	parseNetstat(string(out), set)
}

func parseProcNet(s string, set map[int]bool) {
	for line := range strings.Lines(s) {
		f := strings.Fields(line)
		if len(f) < 4 || f[3] != "0A" {
			continue
		}
		_, port, _ := strings.Cut(f[1], ":")
		if p, err := strconv.ParseInt(port, 16, 32); err == nil {
			set[int(p)] = true
		}
	}
}

// parseNetstat reads lines such as "tcp4 0 0 127.0.0.1.5432 *.* LISTEN".
func parseNetstat(s string, set map[int]bool) {
	for line := range strings.Lines(s) {
		f := strings.Fields(line)
		if len(f) < 6 || f[5] != "LISTEN" {
			continue
		}
		i := strings.LastIndexAny(f[3], ".:")
		if p, err := strconv.Atoi(f[3][i+1:]); err == nil {
			set[p] = true
		}
	}
}
