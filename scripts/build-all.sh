#!/usr/bin/env bash
# Builds Continuum for macOS (arm64, amd64), Linux (amd64, arm64), and Windows
# (amd64, arm64) into $TMPDIR/project-builds/continuum/dist (./dist without
# TMPDIR, or $DIST_DIR) and writes SHA256SUMS there. In ./dist it links
# ./continuum to the host binary.
#
# Usage:
#   scripts/build-all.sh [--test] [--skip-vet] [--version X.Y.Z]
set -euo pipefail

ROOT=$(cd "$(dirname "$0")/.." && pwd)
cd "$ROOT"

RUN_TEST=false
RUN_VET=true
VERSION=""
# Under $TMPDIR, outside the checkout; without TMPDIR, ./dist (not a shared /tmp).
if [[ -z "${DIST_DIR:-}" ]]; then
  if [[ -n "${TMPDIR:-}" ]]; then
    DIST_DIR="${TMPDIR%/}/project-builds/continuum/dist"
  else
    DIST_DIR=dist
  fi
fi

while [[ $# -gt 0 ]]; do
  case "$1" in
    --test)
      RUN_TEST=true
      shift
      ;;
    --skip-vet)
      RUN_VET=false
      shift
      ;;
    --version)
      [[ $# -ge 2 ]] || { echo "error: --version requires an argument" >&2; exit 2; }
      VERSION="$2"
      shift 2
      ;;
    -h|--help)
      sed -n '2,8p' "$0" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *)
      echo "error: unknown option: $1" >&2
      exit 2
      ;;
  esac
done

if [[ -z "$VERSION" ]]; then
  VERSION=$(awk -F'= ' '/^VERSION \?=/ {print $2; exit}' Makefile)
fi
if [[ -z "$VERSION" ]]; then
  echo "error: could not determine VERSION from Makefile" >&2
  exit 1
fi

LDFLAGS="-s -w -X github.com/continuum-dev/continuum/internal/core.Version=${VERSION}"
PLATFORMS=(
  "darwin/arm64"
  "darwin/amd64"
  "linux/amd64"
  "linux/arm64"
  "windows/amd64"
  "windows/arm64"
)

if $RUN_VET; then
  echo "==> Running cross-platform go vet (darwin, linux, windows, freebsd)"
  for os in darwin linux windows freebsd; do
    GOOS="$os" go vet ./...
  done
fi

if $RUN_TEST; then
  echo "==> Running go test ./..."
  go test ./...
fi

echo "==> Building Continuum v${VERSION} for all platforms into ${DIST_DIR}/"
mkdir -p "$DIST_DIR"

artifacts=()
for p in "${PLATFORMS[@]}"; do
  os="${p%/*}"
  arch="${p#*/}"
  ext=""
  if [[ "$os" == "windows" ]]; then
    ext=".exe"
  fi
  name="continuum-${os}-${arch}${ext}"
  out="${DIST_DIR}/$name"
  echo "  building ${out}"
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" \
    go build -trimpath -ldflags "$LDFLAGS" -o "$out" ./cmd/continuum
  artifacts+=("$name")
done

HOST="$(go env GOOS)-$(go env GOARCH)"
HOST_EXT=""
if [[ "$(go env GOOS)" == "windows" ]]; then
  HOST_EXT=".exe"
fi
if [[ "$DIST_DIR" == "dist" && -f "${DIST_DIR}/continuum-${HOST}${HOST_EXT}" ]]; then
  ln -sfn "${DIST_DIR}/continuum-${HOST}${HOST_EXT}" continuum
fi

echo "==> Writing ${DIST_DIR}/SHA256SUMS"
(
  cd "$DIST_DIR"
  if command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "${artifacts[@]}" > SHA256SUMS
  elif command -v sha256sum >/dev/null 2>&1; then
    sha256sum "${artifacts[@]}" > SHA256SUMS
  else
    echo "error: neither shasum nor sha256sum found" >&2
    exit 1
  fi
)

cat "${DIST_DIR}/SHA256SUMS"
echo "==> Done (v${VERSION})"
