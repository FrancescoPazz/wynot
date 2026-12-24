#!/bin/sh
# Builds the release archives into dist/. usage: release.sh <version>
set -eu
version=${1:?usage: release.sh <version>}
rm -rf dist
mkdir dist
for target in darwin/amd64 darwin/arm64 linux/amd64 linux/arm64; do
	os=${target%/*} arch=${target#*/}
	CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags "-s -w -X main.version=$version" -o dist/wynot .
	tar -czf "dist/wynot_${os}_${arch}.tar.gz" -C dist wynot -C .. LICENSE README.md
	rm dist/wynot
done
cd dist
if command -v sha256sum >/dev/null; then sha256sum ./*.tar.gz; else shasum -a 256 ./*.tar.gz; fi | sed 's|\./||' > checksums.txt
