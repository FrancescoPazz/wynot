// Package shell contains the hooks that let wynot notice which commands work
// and which do not, and the rules for which commands are worth noticing.
package shell

import (
	_ "embed"
	"fmt"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"unicode/utf16"
)

//go:embed hook.zsh
var zsh string

//go:embed hook.bash
var bash string

//go:embed hook.fish
var fish string

//go:embed hook.ps1
var powershell string

// Script returns the hook for a shell, with the path of this program filled in.
func Script(name, self string) (string, bool) {
	s, ok := map[string]string{"zsh": zsh, "bash": bash, "fish": fish, "powershell": powershell, "pwsh": powershell}[name]
	quoted := "'" + strings.ReplaceAll(self, "'", `'\''`) + "'"
	switch name {
	case "fish":
		quoted = "'" + strings.NewReplacer(`\`, `\\`, "'", `\'`).Replace(self) + "'"
	case "powershell", "pwsh":
		// Version 5.1 does not read the output of programs as UTF-8.
		quoted = "('"
		for _, c := range utf16.Encode([]rune(strings.ReplaceAll(self, "'", "''"))) {
			if c < 0x80 {
				quoted += string(rune(c))
			} else {
				quoted += fmt.Sprintf("'+[char]%d+'", c)
			}
		}
		quoted += "')"
	}
	return strings.ReplaceAll(s, "@WYNOT@", quoted), ok
}

// Words splits a simple command line the way a shell would. ok is false when
// the line uses pipes, expansions or anything else that needs a real shell.
func Words(line string) ([]string, bool) { return words(line, runtime.GOOS == "windows") }

// On Windows a backslash is part of a path, and a quote inside quotes is written
// twice. What PowerShell and Command Prompt treat differently needs the shell.
func words(line string, windows bool) (words []string, ok bool) {
	special := "|&;<>$`*?~(){}[]#!\n"
	if windows {
		special += ",@^%"
	}
	var cur strings.Builder
	in := false
	quote := byte(0)
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case windows && quote == c && i+1 < len(line) && line[i+1] == c:
			cur.WriteByte(c)
			i++
		case quote == '\'':
			if c == '\'' {
				quote = 0
			} else {
				cur.WriteByte(c)
			}
		case quote == '"':
			switch {
			case c == '"':
				quote = 0
			case c == '$', c == '`', c == '!' && !windows, c == '%' && windows:
				return nil, false
			case c == '\\' && !windows:
				if i+1 < len(line) && strings.IndexByte("\"\\$`", line[i+1]) >= 0 {
					i++
				}
				cur.WriteByte(line[i])
			default:
				cur.WriteByte(c)
			}
		case c == '\'' || c == '"':
			quote, in = c, true
		case c == '\\' && !windows:
			if i+1 == len(line) {
				return nil, false
			}
			i++
			cur.WriteByte(line[i])
			in = true
		case c == ' ' || c == '\t':
			if in {
				words = append(words, cur.String())
				cur.Reset()
				in = false
			}
		case strings.IndexByte(special, c) >= 0:
			return nil, false
		default:
			cur.WriteByte(c)
			in = true
		}
	}
	if quote != 0 {
		return nil, false
	}
	if in {
		words = append(words, cur.String())
	}
	return words, true
}

// Join writes arguments as a command line.
func Join(args []string) string { return join(args, runtime.GOOS == "windows") }

func join(args []string, windows bool) string {
	out := make([]string, len(args))
	for i, a := range args {
		w, ok := words(a, windows)
		switch {
		case ok && len(w) == 1 && w[0] == a:
			out[i] = a
		case !windows:
			out[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		case strings.ContainsAny(a, "\"$`%"):
			out[i] = "'" + strings.ReplaceAll(a, "'", "''") + "'"
		default: // both shells understand these quotes
			out[i] = `"` + a + `"`
		}
	}
	return strings.Join(out, " ")
}

var (
	assignment = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	// PowerShell: $env:CI = "1"; npm test
	psAssignment = regexp.MustCompile(`^\s*\$[\w:{}-]+\s*=\s*("[^"]*"|'[^']*'|[^\s;]+)\s*(;|$)`)
	psCommand    = regexp.MustCompile(`^[A-Z][A-Za-z]+-[A-Z][A-Za-z]+$`)
	extension    = regexp.MustCompile(`(?i)\.(exe|cmd|bat)$`)
)

// program returns the first word that is not a variable assignment.
func program(line string) (name string, rest []string) {
	for psAssignment.MatchString(line) {
		line = psAssignment.ReplaceAllString(line, "")
	}
	f := strings.Fields(line)
	for len(f) > 0 && (assignment.MatchString(f[0]) || slices.Contains([]string{"time", "env", "command", "exec", "&"}, f[0])) {
		f = f[1:]
	}
	if len(f) == 0 {
		return "", nil
	}
	name = strings.Trim(f[0], `"'`)
	return extension.ReplaceAllString(name[strings.LastIndexAny(name, `/\`)+1:], ""), f[1:]
}

// ignored are programs whose exit code says nothing about the project.
var ignored = strings.Fields(`cd ls ll la l pwd cat bat less more head tail vim vi nvim nano emacs hx code cursor zed subl
	git gh glab hub lazygit tig jj man tldr which type where whence echo printf clear reset history exit logout top htop btop
	ps kill pkill killall open xdg-open ssh scp sftp rsync curl wget http ping dig sudo su doas tmux screen fg bg jobs
	export unset source . alias rm mv cp mkdir rmdir touch chmod chown ln find grep rg fd fzf ag sed awk sort uniq wc
	diff tree du df brew apt apt-get dnf pacman wynot codex gemini aider opencode watch sleep test [ z zoxide nvm fnm pyenv
	rbenv asdf mise direnv ncdu file stat date cal bc env printenv set read tee xargs yes true false : pbcopy pbpaste
	dir cls del erase ren copy xcopy robocopy move md rd chdir pushd popd cd.. explorer notepad winget choco scoop tasklist
	taskkill ipconfig setx gci gc sl ii iwr irm iex invoke-webrequest invoke-restmethod invoke-item invoke-expression`)

var interactive = []string{"python", "python3", "ipython", "node", "irb", "iex", "psql", "mysql", "sqlite3", "redis-cli",
	"mongosh", "bash", "zsh", "fish", "sh", "deno", "bun", "php", "ruby", "lua", "ghci", "julia", "R", "scala",
	"powershell", "pwsh", "cmd"}

// Worth reports whether a command's success is worth remembering.
func Worth(line string) bool {
	name, rest := program(line)
	if name[0:min(1, len(name))] == "$" && len(rest) == 0 { // $x shows a variable in PowerShell
		return false
	}
	is := func(w string) bool { return strings.EqualFold(w, name) }
	if name == "" || strings.HasPrefix(line, " ") || slices.ContainsFunc(ignored, is) {
		return false
	}
	// [Environment]::Exit(0), Get-ChildItem and the like. What runs tests is called Invoke-Pester.
	if name[0] == '[' || psCommand.MatchString(name) && !strings.HasPrefix(name, "Invoke-") {
		return false
	}
	if len(rest) == 0 && slices.ContainsFunc(interactive, is) {
		return false
	}
	if name == "docker" && len(rest) > 0 && slices.Contains([]string{"ps", "logs", "exec", "images", "stop", "start", "rm", "rmi", "inspect", "stats"}, rest[0]) {
		return false
	}
	return true
}

var (
	risky     = regexp.MustCompile(`(?i)(^|[^a-z])(deploy|publish|release|push|migrate|migrations?|destroy|apply|terraform|kubectl|helm|ansible-playbook|rollback|seed|prune|upload|rm|rmdir|del|remove-item)([^a-z]|$)`)
	buildMode = regexp.MustCompile(`(?i)(-c|--config|--configuration|--profile|BUILD_TYPE)[ =]release`)
)

// Risky reports whether running a command many times could affect something
// outside the project.
func Risky(line string) bool {
	return slices.ContainsFunc(strings.Fields(buildMode.ReplaceAllString(line, "")), func(w string) bool {
		l := strings.ToLower(w)
		// "--release" is a way to build, and tests of migrations are tests.
		return risky.MatchString(w) && !strings.HasPrefix(w, "-") && !strings.Contains(l, "test") && !strings.Contains(l, "spec")
	})
}

const sensitive = `[A-Za-z0-9_-]*(?:token|secret|passw|passphrase|api_?-?key|access_?-?key|private_?-?key|credential|auth)[A-Za-z0-9_-]*`

// What can follow: text in quotes, also with quotes in it, or anything without spaces.
const (
	double = `"(?:(?:[^"\\]|\\.)*|[^"]*)"`
	single = `'(?:[^']|''|'\\'')*'`
	header = `(?-i:-[A-Za-z]*H|--header)[\s=]*`
	scheme = `:\s*(?:(?:basic|bearer|digest|token)\s+)?`
)

var secrets = []struct {
	find *regexp.Regexp
	with string
}{
	// PowerShell: $env:TOKEN = "x", -Token:x and ConvertTo-SecureString "x"
	{regexp.MustCompile(`(?i)(\$[{a-z:]*` + sensitive + `}?\s*=\s*|\s-` + sensitive + `:|ConvertTo-SecureString\s+(?:-String\s+)?)(?:"(?:[^"\x60]|\x60.|"")*"|` + single + `|[^\s"';-][^\s"';]*)`), "${1}***"},
	// "TOKEN=a b" and -H "Authorization: Basic abc"
	{regexp.MustCompile(`(?i)("` + sensitive + `=|` + header + `"` + sensitive + scheme + `)` + double[1:]), `${1}***"`},
	{regexp.MustCompile(`(?i)('` + sensitive + `=|` + header + `'` + sensitive + scheme + `)` + single[1:]), `${1}***'`},
	// {"password": "a b"}, also within double quotes
	{regexp.MustCompile(`(?i)("` + sensitive + `"\s*:\s*)(?:` + double + `|[^\s,}"]+)`), "${1}***"},
	{regexp.MustCompile(`(?i)(\\"` + sensitive + `\\"\s*:\s*)(?:\\"(?:[^"\\]|\\[^"])*\\"|[^\s,}"\\]+)`), "${1}***"},
	// TOKEN="a b" and --password "a b"
	{regexp.MustCompile(`(?i)(\b` + sensitive + `=)(?:` + double + `|` + single + `|[^\s"'])+`), "${1}***"},
	{regexp.MustCompile(`(?i)(--?` + sensitive + `\s+)(?:` + double + `|` + single + `|[^\s"'-])(?:` + double + `|` + single + `|[^\s"'])*`), "${1}***"},
	{regexp.MustCompile(`(://[^\s/:@]*:)([^\s/@]+)(@)`), "${1}***${3}"},
	{regexp.MustCompile(`(?i)(bearer\s+)([^\s"']+)`), "${1}***"},
}

// Mask hides secrets typed directly into a command.
func Mask(line string) (masked string, changed bool) {
	m := line
	for _, s := range secrets {
		m = s.find.ReplaceAllString(m, s.with)
	}
	return m, m != line
}
