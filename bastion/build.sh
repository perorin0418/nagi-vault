#!/usr/bin/env bash
# nagi-bastion の実行ファイルと rpm を dist/ に作る（cgo なし。Linux から Windows 用も作れる）。
#   ./build.sh                版は git describe から。rpm の版は v1.2.3 の形のタグのときだけ使い、それ以外は 0.0.0
#   VERSION=v0.1.0 ./build.sh
# rpm は nfpm（Go 製）で作る。go run で取ってくるので、Go があれば別に入れる物は無い。
set -euo pipefail
cd "$(dirname "$0")"
VERSION="${VERSION:-$(git describe --tags --always --dirty 2>/dev/null || echo dev)}"
LDFLAGS="-s -w -X main.version=${VERSION}"
rm -rf dist && mkdir -p dist
export CGO_ENABLED=0
for arch in amd64 arm64; do
  GOOS=linux GOARCH=$arch go build -trimpath -ldflags "$LDFLAGS" -o "dist/nagi-bastion-linux-$arch" ./cmd/nagi-bastion
done
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "$LDFLAGS" -o dist/nagi-bastion-windows-amd64.exe ./cmd/nagi-bastion
# タスクトレイ版は、起動時に黒い画面（コンソール）を出さない
GOOS=windows GOARCH=amd64 go build -trimpath -ldflags "$LDFLAGS -H windowsgui" -o dist/nagi-bastion-tray-windows-amd64.exe ./cmd/nagi-bastion-tray
# rpm（x86_64・aarch64）
NFPM="github.com/goreleaser/nfpm/v2/cmd/nfpm@v2.49.0"
if [[ "$VERSION" =~ ^v?([0-9]+\.[0-9]+\.[0-9]+)$ ]]; then RPM_VERSION="${BASH_REMATCH[1]}"; else RPM_VERSION="0.0.0"; fi
for arch in amd64 arm64; do
  sed -e "s/@VERSION@/${RPM_VERSION}/" -e "s/@ARCH@/${arch}/" -e "s/@GOARCH@/${arch}/" packaging/nfpm.yaml > "dist/nfpm-${arch}.yaml"
  # nfpm は nagi-bastion より新しい Go を求めることがあるので、必要な版の Go を自動で取ってくる（GOTOOLCHAIN=auto）
  GOTOOLCHAIN=auto go run "$NFPM" package --config "dist/nfpm-${arch}.yaml" --packager rpm --target dist/
  rm "dist/nfpm-${arch}.yaml"
done

(cd dist && sha256sum -- * > SHA256SUMS)
ls -l dist
