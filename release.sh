#!/bin/sh
# Builds the release archives into dist/. usage: release.sh <version>
set -eu
version=${1:?usage: release.sh <version>}
rm -rf dist
mkdir dist
for target in darwin/amd64 darwin/arm64 linux/amd64 linux/arm64 windows/amd64 windows/arm64; do
	os=${target%/*} arch=${target#*/} exe=wynot
	[ "$os" != windows ] || exe=wynot.exe
	CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags "-s -w -X main.version=$version" -o "dist/$exe" .
	if [ "$os" = windows ]; then
		zip -qj "dist/wynot_${os}_${arch}.zip" "dist/$exe" LICENSE README.md
	else
		tar -czf "dist/wynot_${os}_${arch}.tar.gz" -C dist "$exe" -C .. LICENSE README.md
	fi
	rm "dist/$exe"
done
cd dist
if command -v sha256sum >/dev/null; then sha256sum ./wynot_*; else shasum -a 256 ./wynot_*; fi | sed 's|\./||' > checksums.txt
