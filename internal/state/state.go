// Package state captures everything about a project's surroundings that can
// make a command stop working, and compares two such captures.
//
// Values of environment variables and .env entries are never kept. Only a keyed
// hash is, which is enough to tell that something changed. The few variables in
// safeVars, which describe the toolchain, are the exception.
package state

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/FrancescoPazz/wynot/internal/gitx"
)

// Value is a variable as it was: always a hash, and the text only if harmless.
type Value struct {
	Hash string `json:"h"`
	Text string `json:"v,omitempty"`
}

// State is one capture.
type State struct {
	Time     time.Time                    `json:"time"`
	Tree     string                       `json:"tree"`
	Head     string                       `json:"head,omitempty"`
	Env      map[string]Value             `json:"env"`
	Dotenv   map[string]map[string]string `json:"dotenv,omitempty"`  // file -> key -> hash
	Ignored  map[string]string            `json:"ignored,omitempty"` // small ignored files -> hash
	Tools    map[string]string            `json:"tools,omitempty"`
	Packages map[string]string            `json:"packages,omitempty"`
	Ports    []int                        `json:"ports,omitempty"`
}

// Capture records the current state. dir is where the command runs and command
// is used to decide which tools matter.
func Capture(r *gitx.Repo, dir, command string, key []byte) (*State, error) {
	s := &State{Time: time.Now()}
	tree, err := r.Snapshot() // first, so that it is as close as possible to the run
	if err != nil {
		return nil, err
	}
	s.Tree = tree
	if c, ok := r.Resolve("HEAD"); ok {
		s.Head = c.SHA
	}
	h := hasher(key)
	s.Env = captureEnv(os.Environ(), h)

	var wg sync.WaitGroup
	wg.Go(func() { s.Dotenv, s.Ignored = captureIgnored(r, h) })
	wg.Go(func() { s.Tools = captureTools(r.Root, dir, command) })
	wg.Go(func() { s.Packages = capturePackages(r.Root, dir) })
	wg.Go(func() { s.Ports = listeningPorts() })
	wg.Wait()
	return s, nil
}

func hasher(key []byte) func([]byte) string {
	return func(b []byte) string {
		m := hmac.New(sha256.New, key)
		m.Write(b)
		return hex.EncodeToString(m.Sum(nil)[:8])
	}
}

// safeVars are stored in clear: they configure tools and hold no secrets.
var safeVars = []string{
	"PATH", "NODE_ENV", "RAILS_ENV", "RACK_ENV", "APP_ENV", "FLASK_ENV", "MIX_ENV", "LANG", "LANGUAGE", "TZ",
	"JAVA_HOME", "GOPATH", "GOROOT", "GOFLAGS", "GOOS", "GOARCH", "CGO_ENABLED", "GOTOOLCHAIN", "VIRTUAL_ENV",
	"CONDA_PREFIX", "CONDA_DEFAULT_ENV", "PYTHONPATH", "PYTHONHOME", "PYTHONHASHSEED", "NODE_PATH", "NODE_OPTIONS",
	"CC", "CXX", "CFLAGS", "CXXFLAGS", "LDFLAGS", "RUSTFLAGS", "RUSTUP_TOOLCHAIN", "CARGO_TARGET_DIR", "CI",
	"LD_LIBRARY_PATH", "DYLD_LIBRARY_PATH", "SDKROOT", "PKG_CONFIG_PATH", "NVM_BIN", "NVM_DIR", "SHELL",
	"FORCE_COLOR", "NO_COLOR", "CLICOLOR_FORCE",
}

// noisyVars differ between terminals and sessions without affecting anything.
var noisyVars = []string{
	"_", "PWD", "OLDPWD", "SHLVL", "COLUMNS", "LINES", "WINDOWID", "DISPLAY", "XAUTHORITY", "GPG_TTY", "TTY",
	"PS1", "PS2", "PROMPT", "RPROMPT", "PROMPT_COMMAND", "HISTFILE", "HISTSIZE", "HISTCONTROL", "LS_COLORS", "LSCOLORS",
	"COLORTERM", "COLORFGBG", "TERM", "TERM_PROGRAM", "TERM_PROGRAM_VERSION", "TERM_SESSION_ID", "TERMINFO", "SECURITYSESSIONID",
	"LaunchInstanceID", "INVOCATION_ID", "JOURNAL_STREAM", "MANPATH", "INFOPATH", "PAGER", "LESS", "SESSION_MANAGER",
	"FNM_MULTISHELL_PATH", "MAIL", "DBUS_SESSION_BUS_ADDRESS", "AI_AGENT", "OLDCWD",
	// Windows: PowerShell 5.1 and 7 and Git Bash each set some of these
	"PSModulePath", "SESSIONNAME", "CLIENTNAME", "MSYSTEM", "EXEPATH", "PLINK_PROTOCOL", "ORIGINAL_PATH", "ORIGINAL_TEMP", "ORIGINAL_TMP",
}

var noisyPrefixes = []string{
	"SSH_", "TMUX", "STY", "XDG_", "ITERM", "KITTY_", "WEZTERM_", "ALACRITTY_", "GHOSTTY_", "KONSOLE_", "VTE_", "WT_",
	"VSCODE_", "CURSOR_", "ZED_", "STARSHIP_", "P9K_", "_P9K", "POWERLEVEL9K_", "ZSH_", "BASH_", "FISH_", "__", "ATUIN_",
	"DIRENV_", "MISE_", "CODEX_", "GNOME_", "KDE_", "GTK_", "QT_", "WAYLAND_", "GIT_", "LC_TERMINAL", "npm_", "WYNOT_",
	"MSYSTEM_", "MINGW_", "EFC_",
}

func noisy(name string) bool {
	return slices.ContainsFunc(noisyVars, func(v string) bool { return VarName(v) == name }) ||
		slices.ContainsFunc(noisyPrefixes, func(p string) bool { return strings.HasPrefix(name, VarName(p)) })
}

// VarName makes names of variables comparable: on Windows, Path is PATH.
func VarName(name string) string {
	if runtime.GOOS == "windows" {
		return strings.ToUpper(name)
	}
	return name
}

// WithVar returns the variables with one of them set to a value, or removed.
func WithVar(env []string, name string, val *string) []string {
	env = slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		k, _, _ := strings.Cut(kv, "=")
		return VarName(k) == VarName(name)
	})
	if val != nil {
		env = append(env, name+"="+*val)
	}
	return env
}

func captureEnv(environ []string, hash func([]byte) string) map[string]Value {
	env := map[string]Value{}
	for _, kv := range environ {
		name, val, ok := strings.Cut(kv, "=")
		name = VarName(name)
		if !ok || name == "" || noisy(name) {
			continue
		}
		if name == "PATH" {
			val = normalizePath(val)
		}
		v := Value{Hash: hash([]byte(val))}
		if slices.Contains(safeVars, name) || strings.HasPrefix(name, "LC_") {
			v.Text = val
		}
		env[name] = v
	}
	return env
}

// normalizePath drops repeated entries and the per-shell directories that some
// version managers create.
func normalizePath(p string) string {
	var out []string
	for _, d := range filepath.SplitList(p) {
		if d == "" || strings.Contains(d, "fnm_multishells") || slices.Contains(out, d) {
			continue
		}
		out = append(out, d)
	}
	return strings.Join(out, string(os.PathListSeparator))
}

const (
	maxIgnoredFile  = 256 << 10
	maxIgnoredFiles = 300
)

var noisyIgnored = []string{".log", ".tsbuildinfo", ".pyc", ".swp", ".swo", ".pid", ".lock", ".o", ".obj", ".so", ".a", ".class", ".map", "~"}

func captureIgnored(r *gitx.Repo, hash func([]byte) string) (dotenv map[string]map[string]string, files map[string]string) {
	dotenv, files = map[string]map[string]string{}, map[string]string{}
	paths, err := r.Ignored()
	if err != nil {
		return
	}
	for _, p := range paths {
		if strings.HasSuffix(p, "/") || filepath.Base(p) == ".DS_Store" || strings.HasPrefix(filepath.Base(p), ".coverage") ||
			strings.HasSuffix(p, "cache") || slices.ContainsFunc(noisyIgnored, func(s string) bool { return strings.HasSuffix(p, s) }) {
			continue
		}
		full := filepath.Join(r.Root, p)
		fi, err := os.Stat(full)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() > maxIgnoredFile || len(files) >= maxIgnoredFiles {
			continue
		}
		b, err := os.ReadFile(full)
		if err != nil {
			continue
		}
		if gitx.IsDotenv(p) {
			keys := map[string]string{}
			for k, v := range ParseDotenv(b) {
				keys[k] = hash([]byte(v))
			}
			dotenv[p] = keys
		} else {
			files[p] = hash(b)
		}
	}
	return
}

// ParseDotenv reads KEY=value lines. It is only used to compare files, so the
// value is kept as written.
func ParseDotenv(b []byte) map[string]string {
	out := map[string]string{}
	for line := range strings.Lines(string(b)) {
		if k, v, ok := dotenvLine(line); ok {
			out[k] = v
		}
	}
	return out
}

func dotenvLine(line string) (key, value string, ok bool) {
	line = strings.TrimSpace(line)
	line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
	if line == "" || line[0] == '#' {
		return "", "", false
	}
	k, v, ok := strings.Cut(line, "=")
	k = strings.TrimSpace(k)
	if !ok || k == "" || strings.ContainsAny(k, " \t\"'") {
		return "", "", false
	}
	return k, strings.TrimSpace(v), true
}

// WithoutKeys returns a .env file with the given keys removed.
func WithoutKeys(b []byte, drop func(key string) bool) []byte {
	var out strings.Builder
	for line := range strings.Lines(string(b)) {
		if k, _, ok := dotenvLine(line); ok && drop(k) {
			continue
		}
		out.WriteString(line)
	}
	return []byte(out.String())
}
