# Changelog

What changes for people who use `wynot`. Version numbers follow [semantic versioning](https://semver.org): before 1.0, a new second number may change how things work.

## Unreleased

- **Fixed:** `wynot` could miss a change made in the same second as the last commit, and then name an older one or none at all ([#18](https://github.com/FrancescoPazz/wynot/issues/18)).
- **Fixed:** `wynot` could call a command flaky when the command itself changed a file of the project within a few milliseconds ([#7](https://github.com/FrancescoPazz/wynot/issues/7)).
- **Fixed:** in a file with both kinds of line endings, `wynot` could name lines that had not changed, and `wynot undo` changed their endings. This happens when Git converts line endings (`core.autocrlf` or `eol=crlf`) and something adds a line with the other kind ([#21](https://github.com/FrancescoPazz/wynot/pull/21)).

## [0.1.1](https://github.com/FrancescoPazz/wynot/releases/tag/v0.1.1) - 2026-12-24

The first release, for macOS and Linux.

Version 0.1.0 was tagged but never released, because its build failed.
