package state

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

type tool struct {
	args  []string
	files []string // the tool matters when one of these exists
}

var tools = map[string]tool{
	"node":    {[]string{"--version"}, []string{"package.json"}},
	"npm":     {[]string{"--version"}, []string{"package-lock.json"}},
	"pnpm":    {[]string{"--version"}, []string{"pnpm-lock.yaml"}},
	"yarn":    {[]string{"--version"}, []string{"yarn.lock"}},
	"bun":     {[]string{"--version"}, []string{"bun.lock", "bun.lockb"}},
	"deno":    {[]string{"--version"}, []string{"deno.json", "deno.jsonc"}},
	"python3": {[]string{"--version"}, []string{"pyproject.toml", "setup.py", "requirements.txt", "tox.ini", "pytest.ini"}},
	"python":  {[]string{"--version"}, []string{"pyproject.toml", "setup.py", "requirements.txt"}},
	"uv":      {[]string{"--version"}, []string{"uv.lock"}},
	"go":      {[]string{"version"}, []string{"go.mod"}},
	"rustc":   {[]string{"--version"}, []string{"Cargo.toml"}},
	"ruby":    {[]string{"--version"}, []string{"Gemfile"}},
	"java":    {[]string{"-version"}, []string{"pom.xml", "build.gradle", "build.gradle.kts", "build.sbt"}},
	"php":     {[]string{"--version"}, []string{"composer.json"}},
	"elixir":  {[]string{"--short-version"}, []string{"mix.exs"}},
	"gcc":     {[]string{"--version"}, []string{"Makefile", "CMakeLists.txt"}},
	"clang":   {[]string{"--version"}, []string{"Makefile", "CMakeLists.txt"}},
	"cmake":   {[]string{"--version"}, []string{"CMakeLists.txt"}},
	"make":    {[]string{"--version"}, nil},
	"swift":   {[]string{"--version"}, []string{"Package.swift"}},
	"dotnet":  {[]string{"--version"}, []string{"global.json"}},
	"docker":  {[]string{"--version"}, nil},
}

var versionRE = regexp.MustCompile(`\d+(\.\d+)+[\w.+-]*`)

func captureTools(root, dir, command string) map[string]string {
	words := strings.Fields(command)
	out := map[string]string{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for name, t := range tools {
		wanted := slices.Contains(words, name) || slices.ContainsFunc(t.files, func(f string) bool {
			return exists(filepath.Join(root, f)) || exists(filepath.Join(dir, f))
		})
		if !wanted {
			continue
		}
		wg.Go(func() {
			if v := version(name, t.args, dir); v != "" {
				mu.Lock()
				out[name] = v
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return out
}

func version(name string, args []string, dir string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir // version managers pick a version by directory
	out, err := cmd.CombinedOutput()
	if err != nil {
		return ""
	}
	return versionRE.FindString(string(out))
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// capturePackages lists what is actually installed, which is not always what
// the lockfile says.
func capturePackages(root, dir string) map[string]string {
	out := map[string]string{}
	dirs := []string{dir}
	if dir != root {
		dirs = append(dirs, root)
	}
	for _, d := range dirs {
		if nodePackages(filepath.Join(d, "node_modules"), out) {
			break
		}
	}
	venvs := []string{os.Getenv("VIRTUAL_ENV")}
	for _, d := range dirs {
		venvs = append(venvs, filepath.Join(d, ".venv"), filepath.Join(d, "venv"))
	}
	for _, v := range venvs {
		if v != "" && pythonPackages(v, out) {
			break
		}
	}
	return out
}

func nodePackages(nm string, out map[string]string) bool {
	if b, err := os.ReadFile(filepath.Join(nm, ".package-lock.json")); err == nil {
		var lock struct {
			Packages map[string]struct {
				Version string
				Link    bool
			}
		}
		if json.Unmarshal(b, &lock) == nil {
			for p, v := range lock.Packages {
				// Nested copies keep their full path, so that they stay distinct.
				if name := strings.TrimPrefix(p, "node_modules/"); name != p && !v.Link {
					out["npm "+name] = v.Version
				}
			}
			return true
		}
	}
	entries, err := os.ReadDir(nm)
	if err != nil {
		return false
	}
	var names []string
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "@") {
			scoped, _ := os.ReadDir(filepath.Join(nm, e.Name()))
			for _, s := range scoped {
				names = append(names, e.Name()+"/"+s.Name())
			}
		} else if !strings.HasPrefix(e.Name(), ".") {
			names = append(names, e.Name())
		}
	}
	for _, n := range names[:min(len(names), 3000)] {
		b, err := os.ReadFile(filepath.Join(nm, n, "package.json"))
		if err != nil {
			continue
		}
		var p struct{ Version string }
		if json.Unmarshal(b, &p) == nil && p.Version != "" {
			out["npm "+n] = p.Version
		}
	}
	return true
}

func pythonPackages(venv string, out map[string]string) bool {
	found := false
	for _, sp := range SitePackages(venv) {
		entries, err := os.ReadDir(sp)
		if err != nil {
			continue
		}
		found = true
		for _, e := range entries {
			name, ok := strings.CutSuffix(e.Name(), ".dist-info")
			if !ok {
				continue
			}
			if i := strings.LastIndexByte(name, '-'); i > 0 {
				out["pip "+name[:i]] = name[i+1:]
			}
		}
	}
	return found
}

// SitePackages finds the package directories of a Python virtual environment.
func SitePackages(venv string) []string {
	m, _ := fs.Glob(os.DirFS(venv), "lib/python*/site-packages")
	if len(m) == 0 {
		m, _ = fs.Glob(os.DirFS(venv), "Lib/site-packages") // Windows
	}
	for i := range m {
		m[i] = filepath.Join(venv, m[i])
	}
	return m
}
