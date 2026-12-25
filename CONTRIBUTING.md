# Contributing

You need Go 1.25 or later and Git. There are no other dependencies, and it should stay that way.

    go test ./...

The shell hook tests also want `python3`, and skip the shells you do not have.

On Windows only part of the tests run for now, while [support for it](https://github.com/FrancescoPazz/wynot/issues/1) is being written.

**wynot blamed the wrong thing?** That is the most useful bug report there is. Please include what it printed and, if you can, a repository where it happens.

## Finding your way around

| Path | What it does |
| --- | --- |
| `internal/hunt` | The search: find a version that works, then narrow the difference |
| `internal/ddmin` | The two algorithms behind it, independent of everything else |
| `internal/linediff` | Splits files into changes that can be undone one by one |
| `internal/sandbox` | The throwaway copy, and running commands in it |
| `internal/gitx` | Snapshots of a project through Git, without touching its `.git` |
| `internal/state` | Everything around the code: variables, versions, packages, services |
| `internal/store` | What is remembered between runs |
| `internal/shell` | Hooks for zsh, bash and fish |
| `internal/fsx` | What differs between file systems: links, permissions, files in use |
| `internal/gittest` | Small projects for the tests |

What differs between systems lives in files ending in `_unix.go` and `_windows.go`. Everything else is shared.

Two promises must hold, and tests check both: the project is never modified, and values of variables are never written to disk.

`bench/` measures how often the answer is right. If you change the search, run it before and after.
