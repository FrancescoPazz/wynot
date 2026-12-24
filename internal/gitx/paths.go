package gitx

import (
	"path"
	"slices"
	"strings"
)

// dependencyDirs hold installed packages: large, and never edited by hand.
var dependencyDirs = []string{
	"node_modules", ".venv", "venv", "vendor", ".bundle", "Pods", "deps", "bower_components",
	"elm-stuff", ".pnpm-store", ".yarn",
}

// outputDirs hold things the command itself produces.
var outputDirs = []string{
	"target", "dist", "build", "out", "_build", ".next", ".nuxt", ".svelte-kit", ".turbo", ".parcel-cache",
	".cache", ".gradle", "coverage", "htmlcov", "__pycache__", ".pytest_cache", ".mypy_cache", ".ruff_cache",
	".tox", ".nox", ".eggs", ".hypothesis", ".vite", ".angular", ".dart_tool", ".terraform", "DerivedData", "tmp",
	".idea", ".vs", "obj",
}

// neverSource are skipped even when a project forgot to ignore them.
var neverSource = []string{"node_modules", ".venv", "venv", "bower_components", ".pnpm-store", "__pycache__"}

// IsDependencyDir reports whether a directory name holds installed packages.
func IsDependencyDir(p string) bool {
	return slices.Contains(dependencyDirs, path.Base(strings.TrimSuffix(p, "/")))
}

// IsOutputDir reports whether a directory name holds build output or caches.
func IsOutputDir(p string) bool {
	b := path.Base(strings.TrimSuffix(p, "/"))
	return slices.Contains(outputDirs, b) || strings.HasSuffix(b, ".egg-info")
}

// InDir reports whether any component of p is one of names.
func InDir(p string, names []string) bool {
	for _, part := range strings.Split(p, "/") {
		if slices.Contains(names, part) {
			return true
		}
	}
	return false
}

// IsDotenv recognises .env files, except the examples meant to be shared.
func IsDotenv(p string) bool {
	b := path.Base(p)
	if b == ".envrc" || b == ".dev.vars" {
		return true
	}
	if b != ".env" && !strings.HasPrefix(b, ".env.") {
		return false
	}
	for _, s := range []string{"example", "sample", "template", "dist", "defaults", "schema"} {
		if strings.HasSuffix(b, "."+s) {
			return false
		}
	}
	return true
}

// LooksSecret recognises files whose content must never be copied to wynot's
// storage. It only matters for files that Git does not already track.
func LooksSecret(p string) bool {
	if IsDotenv(p) {
		return true
	}
	b := strings.ToLower(path.Base(p))
	for _, s := range []string{".pem", ".key", ".p12", ".pfx", ".jks", ".keystore", ".kdbx", ".tfstate", ".tfvars", ".ovpn"} {
		if strings.HasSuffix(b, s) {
			return true
		}
	}
	for _, s := range []string{"id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", ".npmrc", ".pypirc", ".netrc", ".git-credentials"} {
		if b == s {
			return true
		}
	}
	return strings.HasPrefix(b, "credentials") || strings.HasPrefix(b, "secrets") || strings.HasPrefix(b, "service-account") || strings.HasPrefix(b, "service_account")
}
