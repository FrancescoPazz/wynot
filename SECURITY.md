# Security

## Reporting a problem

Please report security problems in private: [open a private report](https://github.com/FrancescoPazz/wynot/security/advisories/new). Do not use a public issue.

Tell us what happened, your version of `wynot` and your system and, if you can, the smallest steps that show the problem. Please leave out real passwords and keys.

Only the latest release gets fixes.

## What counts

`wynot` makes two promises. If either one is broken, it is a security problem:

- Your project is never modified, except by `wynot undo`.
- Values of environment variables are never written to disk, except for a [short list](internal/state/state.go) of variables that configure tools, such as `PATH`.

The same goes for anything that lets another user read what `wynot` stores, or that makes `install.sh` or `install.ps1` install something else.

## What to expect

- `wynot` runs your command many times, with your permissions. The throwaway copy protects your files, but it does not isolate the command. Do not use it on code you do not trust.
- The throwaway copy also contains files that Git ignores, such as `.env`. It is in the temporary directory of your system, only you can read it, and it is deleted at the end. If `wynot` is killed, the copy stays there until you use `wynot` again, two days later or more.
