# wynot

**It worked yesterday. `wynot` finds the line that broke it.**

![A terminal: "wynot npm test" runs a failing test suite, tries 15 versions of the project in less than eight seconds, and points at one changed line, Math.round replaced by Math.floor, in a commit called "code style pass".](docs/demo.gif)

Put `wynot` in front of a command that has stopped working. It finds a version of your project that still works, then narrows down the difference by running your command again and again in a throwaway copy, until one change is left.

- **It sees what `git bisect` cannot.** Uncommitted edits, untracked files, environment variables, `.env`. And it stops at the line, not at the commit.
- **It needs no setup.** No good commit to look up, no script to write, no clean working tree. Any language, any command with an exit code.
- **It never touches your files.** Your project is only read, until you say `wynot undo`.

It is a single program with no dependencies, no account, no network access and no AI.

## Install

```sh
curl -fsSL https://raw.githubusercontent.com/FrancescoPazz/wynot/main/install.sh | sh
```

On Windows, in PowerShell or in the Command Prompt:

```powershell
powershell -c "irm https://raw.githubusercontent.com/FrancescoPazz/wynot/main/install.ps1 | iex"
```

or, with Go 1.25 or later:

```sh
go install github.com/FrancescoPazz/wynot@latest
```

It runs on macOS, Linux and Windows 10 or later. You need Git.

## Use

```sh
wynot npm test
wynot pytest tests/test_login.py
wynot 'make && ./build/app --selftest'
```

A line with `&&` or a pipe goes in quotes. In the Command Prompt of Windows they have to be double quotes.

If the command passes, nothing happens, except that `wynot` remembers the state in which it did. If it fails, the search starts. The exit code is always that of your command.

Then, to take back exactly the change it found, and nothing else:

```sh
wynot undo     # and again, to put it back
```

### Let it watch

With a shell hook, `wynot` notices by itself which commands work, so it knows about variables, tool versions, installed packages and local services too, and not only about files.

```sh
echo 'eval "$(wynot init zsh)"' >> ~/.zshrc       # zsh
echo 'eval "$(wynot init bash)"' >> ~/.bashrc     # bash
echo 'wynot init fish | source' >> ~/.config/fish/config.fish
```

On Windows, in PowerShell:

```powershell
New-Item -ItemType Directory -Force (Split-Path $PROFILE) | Out-Null
Add-Content $PROFILE 'wynot init powershell | Out-String | Invoke-Expression'
```

If PowerShell then refuses to load your profile, allow the scripts that you write yourself with `Set-ExecutionPolicy -Scope CurrentUser RemoteSigned`. There is no hook for the Command Prompt.

It adds a few milliseconds to each prompt, or less than a tenth of a second on Windows, and does the rest in the background. When something that used to work fails, you get one line. Type `wynot` to find out more:

```console
$ npm test
...
↯ this worked yesterday at 18:42. To find what broke it: wynot
```

### Sometimes it is not your code

If your command still fails with all files put back, `wynot` says so, and lists what else is different:

```console
  It is not your code.
  npm test still fails with your files put back as they were when it last worked.

  What else changed since then:
    service  PostgreSQL (port 5432) was running, now it is not
    version  node 22.14.0 → 24.2.0
    .env     DATABASE_URL changed
```

It also recognises stale build output, dirty caches and commands that are simply flaky.

### Options

| | |
| --- | --- |
| `--good <commit>` | Start from a version you know works, instead of looking for one |
| `--keep <path>` | Leave this file as it is now in every version that is tried |
| `--json` | Print the result as JSON, for scripts, editors and coding agents |
| `--allow-changes` | Go on if the command changes installed packages or other files that are [not copied](#limits) |
| `--max-runs <n>` | Stop after this many runs. The default is 200; Ctrl-C works too |
| `--yes` | Do not ask. Without it, commands that look like a deploy or a migration are not repeated |

**In CI**, after a failed run on a full clone: `wynot --json --good ${{ github.event.before }} npm test`

**For coding agents**, a line for your `AGENTS.md`: *When a command that used to pass fails, run `wynot --json <command>` before changing anything. It returns the lines that broke it.*

## How it works

In 1999 Andreas Zeller published a paper with the best title in software engineering: [*Yesterday, my program worked. Today, it does not. Why?*](https://www.st.cs.uni-saarland.de/publications/details/zeller-esec-1999) It describes how to find the culprit among many changes by undoing some of them, running the program, and repeating. He used it to find one bad line among 178,000 changed lines of GDB. His prototype was called WYNOT, for *worked yesterday, not today*. This project is not related to it, but it borrows the idea and, with gratitude, the name.

1. **Find a version that works:** the last recorded pass, or else a recent commit, looking back 1, 2, 4, 8… commits.
2. **Find the commit** after which it fails, like `git bisect`. Your uncommitted changes count as one more commit.
3. **Find the change** within it: files first, then blocks of lines, then lines. Undoing a random half of a big change mostly just breaks the build, so `wynot` looks at *how* the command fails. The same error as before means that what was undone is innocent. A different error proves nothing, and the group is split up.
4. **Look behind tests.** If a new test is what made the command fail, the test is probably right. `wynot` keeps it and searches again, among older versions, for the bug it caught.
5. **Check the answer.** Your project with only that change undone must pass, and your project as it is must fail once more. If not, you are told that the command is flaky instead of being given a wrong answer.

## Does it find the right line?

**On a real bug.** Click 8.2.1, the Python library, shipped with a [regression](https://github.com/pallets/click/issues/2939) in its test runner. Take the version before the fix, add the test from the fix, and run `wynot pytest tests/test_chain.py`. After 17 runs and 8 seconds it points at six lines in `src/click/testing.py` and at commit `262bdf0`. The fix names the same commit as the cause, and removes the same six lines.

**On 36 planted bugs.** Each trial takes the difference between two real versions of a project, between 2 and 1,116 files, and breaks one line that already existed and is covered by the tests. `wynot` is told nothing but the test command.

| | Tests | Bug in the working tree, with all other changes uncommitted | Bug in one of many commits | Median runs |
| --- | --- | --- | --- | --- |
| [Click](https://github.com/pallets/click) | Python | 6 of 6 | 6 of 6 | 27 |
| [Express](https://github.com/expressjs/express) | JavaScript | 6 of 6 | 6 of 6 | 11 |
| [toml](https://github.com/BurntSushi/toml) | Go | 5 of 6 | 6 of 6 | 17 |

A trial counts only if the answer is exactly the planted line and nothing else. When the bug was in a commit, the commit was right all 18 times. The one miss, among 1,115 changed files, ran out of attempts and said so. The [script](bench/bench.py) and the [raw results](bench/results.jsonl) are in this repository.

## Limits

- **It runs your command many times.** Ten to thirty runs are typical. If your tests take a minute, name the one that fails.
- **It needs a version that works.** For something that never did, there is nothing to compare with.
- **The copy is not perfect.** It has no `.git` directory and a different path. If your command only fails in the original, `wynot` tells you.
- **Large projects are not copied completely.** Installed packages, virtual environments and other large ignored directories are copied too, which can take some seconds, and space on the disk until `wynot` has finished. But if there are more than 30,000 files or, except on most Macs, 1 GB in them, or if it takes longer than 30 seconds, `wynot` links the rest. A command that writes through such a link changes the real files, and so does one that has the full path of your project in it. `wynot` cannot prevent that, but it checks after every run, stops, and lists the files that changed.
- **Effects outside the project are real.** If your tests write to a shared database, every run does.
- **Not everything can be undone.** Versions, packages, services and changed secrets are reported, not tested. The same goes for large directories that Git ignores now but did not ignore in an older version.
- **Windows PowerShell 5.1 loses quotes.** It removes double quotes inside an argument before `wynot` sees them, so `wynot 'echo "a b"'` runs `echo a b`. PowerShell 7 does not.

## Privacy

Everything stays on your computer, in `~/.local/share/wynot` or, on Windows, in `%LOCALAPPDATA%\wynot`, readable only by you. Values of environment variables and `.env` entries are never stored, only a keyed hash that shows *whether* they changed. The exception is a short list of variables that configure tools, such as `PATH` and `NODE_ENV`. Files that Git ignores or that look like secrets are never copied there. Commands typed with a leading space are ignored, and passwords within commands are masked. `wynot forget --all` deletes the lot.

## Related

[`git bisect`](https://git-scm.com/docs/git-bisect) is excellent if the bug is in a commit and your working tree is clean. [WhyChanged](https://github.com/TigerWorksOSS/whychanged) lists what changed around a command since it last worked. [C-Reduce](https://github.com/csmith-project/creduce) applies the same family of algorithms to shrinking test cases.

## License

[MIT](LICENSE). Contributions are welcome, and [wrong answers](https://github.com/FrancescoPazz/wynot/issues/new?template=wrong-answer.yml) most of all.
