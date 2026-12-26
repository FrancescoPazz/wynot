# Changelog

What changes for people who use `wynot`. Version numbers follow [semantic versioning](https://semver.org): before 1.0, a new second number may change how things work.

## [0.5.1](https://github.com/FrancescoPazz/wynot/releases/tag/v0.5.1) - 2026-12-26

- **Fixed:** on Windows, `wynot` did not find a changed package if [uv](https://docs.astral.sh/uv/) had made the virtual environment, for example with `uv run pytest`. It said that it could not find a version that works, because `pytest.exe` and similar programs still used the packages of your project instead of those in the throwaway copy ([#46](https://github.com/FrancescoPazz/wynot/issues/46)).

## [0.5.0](https://github.com/FrancescoPazz/wynot/releases/tag/v0.5.0) - 2026-12-26

- **Changed:** on Linux and Windows, too, the throwaway copy now has its own installed packages, virtual environments and other large ignored directories, instead of links to the real ones. A command that writes into them, such as `pip install` or `prisma generate`, no longer changes your project, and `wynot` goes on. Before, it stopped, and could leave an older version of a package in your virtual environment. Every run starts with the packages that your project has now. Copying takes time: in a project with 25,000 installed files, about 3 seconds more on Linux and 10 on Windows, each time that a command has failed ([#14](https://github.com/FrancescoPazz/wynot/issues/14)).
- **Changed:** if there are more than 30,000 of these files, the smaller directories are still copied, on macOS too. Only the rest is linked. Where the disk has to copy the data, the same goes for more than 1 GB, and if copying takes longer than 30 seconds.

## [0.4.1](https://github.com/FrancescoPazz/wynot/releases/tag/v0.4.1) - 2026-12-26

- **Fixed:** `wynot` stopped with an error if a file had become a directory since the command last worked, or the other way round, or if a directory had become a symbolic link. It now goes on and names the change. If taking it back would mean replacing one with the other, it does not offer `wynot undo` ([#38](https://github.com/FrancescoPazz/wynot/issues/38)).
- **Fixed:** on Windows and on most Macs, `wynot` could go wrong if a name had changed only in upper and lower case since the command last worked, for example from `Readme` to `README`. It said that no version works, called the command flaky, or stopped with an error. If such a change is to blame, it no longer offers `wynot undo`, which refused to work anyway ([#41](https://github.com/FrancescoPazz/wynot/pull/41)).

## [0.4.0](https://github.com/FrancescoPazz/wynot/releases/tag/v0.4.0) - 2026-12-26

- **Fixed:** `wynot` could overwrite your files with older versions of them, in installed packages and in ignored directories larger than 64 MB. This happened if a version that it tried had those files in it, because Git did not ignore them then: for example an `uploads` directory that you added to `.gitignore` after the command last worked, or a `vendor` directory that used to be in Git. It now leaves these directories as they are, and says so if it cannot find the change ([#34](https://github.com/FrancescoPazz/wynot/issues/34)).
- **Changed:** on macOS, the throwaway copy has its own installed packages, virtual environments and other large ignored directories, instead of links to the real ones. A command that writes into them, such as `pip install`, no longer changes your project, and `wynot` goes on. Every run starts with the packages that your project has now. This takes no space on the disk, but up to a few seconds, and again each time the command changes them. With more than 30,000 files, or on a disk that cannot do it, they are still links ([#14](https://github.com/FrancescoPazz/wynot/issues/14)).
- **Fixed:** `wynot` did not notice when a command changed packages that Bun or Deno had installed, or the client that `prisma generate` writes. They are in hidden directories of `node_modules`. So on Linux and Windows it now stops if the command contains `prisma generate`, unless you add `--allow-changes` ([#14](https://github.com/FrancescoPazz/wynot/issues/14)).
- **Fixed:** a relative link to something outside the project, such as `conf -> ../shared/conf`, led nowhere in the throwaway copy. A command that needs it failed there for no good reason ([#31](https://github.com/FrancescoPazz/wynot/issues/31)).

## [0.3.0](https://github.com/FrancescoPazz/wynot/releases/tag/v0.3.0) - 2026-12-25

- **Added:** `wynot` stops, and lists the files, if a command changes installed packages, a virtual environment or another large ignored directory of the real project. It used to say nothing. It still cannot prevent the change. To go on anyway, for example because another program writes there, add `--allow-changes` ([#14](https://github.com/FrancescoPazz/wynot/issues/14)).
- **Fixed:** on Windows, the installer could fail if a virus scanner was reading the new program ([#27](https://github.com/FrancescoPazz/wynot/pull/27)).

## [0.2.0](https://github.com/FrancescoPazz/wynot/releases/tag/v0.2.0) - 2026-12-25

- **Added:** Windows, without WSL. `wynot` works in PowerShell, in the Command Prompt and in Git Bash. There is an installer, and `wynot init powershell` prints a shell hook ([#1](https://github.com/FrancescoPazz/wynot/issues/1)).

## [0.1.2](https://github.com/FrancescoPazz/wynot/releases/tag/v0.1.2) - 2026-12-25

- **Fixed:** a command that installs packages, such as `npm install`, could change files right inside the real `node_modules`. If you stopped `wynot` halfway, npm was left with a wrong list of what is installed. Tests could also change an ignored file larger than 64 MB, such as a database. These files are now copied. Installed packages themselves are still linked, so a command that writes into them changes the real ones ([#14](https://github.com/FrancescoPazz/wynot/issues/14)).
- **Fixed:** a password typed in a command was only partly hidden in the history of `wynot` if it had a space or a quote in it, and not at all in headers such as `X-Api-Key` and in JSON. To delete what was recorded before, run `wynot forget --all` ([#20](https://github.com/FrancescoPazz/wynot/pull/20)).
- **Fixed:** `wynot` could miss a change made in the same second as the last commit, and then name an older one or none at all ([#18](https://github.com/FrancescoPazz/wynot/issues/18)).
- **Fixed:** a socket or a pipe in an ignored directory, such as `tmp/server.sock`, made `wynot` leave the files after it out of its copy. A command that needs them could then fail there for no good reason ([#22](https://github.com/FrancescoPazz/wynot/pull/22)).
- **Fixed:** `wynot` could call a command flaky when the command itself changed a file of the project within a few milliseconds ([#7](https://github.com/FrancescoPazz/wynot/issues/7)).
- **Fixed:** in a file with both kinds of line endings, `wynot` could name lines that had not changed, and `wynot undo` changed their endings. This happens when Git converts line endings (`core.autocrlf` or `eol=crlf`) and something adds a line with the other kind ([#21](https://github.com/FrancescoPazz/wynot/pull/21)).

## [0.1.1](https://github.com/FrancescoPazz/wynot/releases/tag/v0.1.1) - 2026-12-24

The first release, for macOS and Linux.

Version 0.1.0 was tagged but never released, because its build failed.
