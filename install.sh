#!/bin/sh
# Installs the latest release of wynot into ~/.local/bin, or $WYNOT_BIN.
# usage: curl -fsSL https://raw.githubusercontent.com/FrancescoPazz/wynot/main/install.sh | sh
set -eu

main() {
	base=${WYNOT_URL:-https://github.com/FrancescoPazz/wynot/releases/latest/download}
	bin=${WYNOT_BIN:-$HOME/.local/bin}

	case $(uname -s) in
		Darwin) os=darwin ;;
		Linux) os=linux ;;
		MINGW* | MSYS* | CYGWIN*) fail 'on Windows, use: powershell -c "irm https://raw.githubusercontent.com/FrancescoPazz/wynot/main/install.ps1 | iex"' ;;
		*) fail "wynot runs on macOS, Linux and Windows" ;;
	esac
	case $(uname -m) in
		x86_64 | amd64) arch=amd64 ;;
		arm64 | aarch64) arch=arm64 ;;
		*) fail "there is no release for $(uname -m); try: go install github.com/FrancescoPazz/wynot@latest" ;;
	esac
	file=wynot_${os}_${arch}.tar.gz

	tmp=$(mktemp -d)
	trap 'rm -rf "$tmp"' EXIT
	curl -fsSL "$base/$file" -o "$tmp/$file" || fail "could not download $base/$file"
	curl -fsSL "$base/checksums.txt" -o "$tmp/checksums.txt" || fail "could not download the checksums"

	want=$(awk -v f="$file" '$2 == f { print $1 }' "$tmp/checksums.txt")
	if command -v sha256sum >/dev/null; then
		got=$(sha256sum "$tmp/$file" | cut -d' ' -f1)
	else
		got=$(shasum -a 256 "$tmp/$file" | cut -d' ' -f1)
	fi
	[ -n "$want" ] && [ "$want" = "$got" ] || fail "the download is damaged: checksum mismatch"

	tar -xzf "$tmp/$file" -C "$tmp" wynot
	mkdir -p "$bin"
	mv "$tmp/wynot" "$bin/wynot"
	echo "Installed $("$bin/wynot" --version) in $bin"
	case ":$PATH:" in
		*":$bin:"*) ;;
		*) echo "Add it to your PATH: export PATH=\"$bin:\$PATH\"" ;;
	esac
}

fail() {
	echo "install: $1" >&2
	exit 1
}

main
