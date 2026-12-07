#!/bin/sh
set -eu

if [ "$#" -ne 2 ]; then
    echo "usage: build/windows/package.sh <major.minor.patch> <amd64|arm64>" >&2
    exit 2
fi
version=$1
arch=$2
case "$version" in
    ''|*[!0-9.]*) echo "invalid installer version: $version" >&2; exit 2 ;;
esac
if ! printf '%s\n' "$version" | awk -F. 'NF != 3 {exit 1} {for (i = 1; i <= 3; i++) if ($i !~ /^[0-9]+$/ || $i > 65535) exit 1}'; then
    echo "installer version must have three numbers between 0 and 65535" >&2
    exit 2
fi
case "$arch" in
    amd64|arm64) ;;
    *) echo "unsupported Windows architecture: $arch" >&2; exit 2 ;;
esac

if ! command -v makensis >/dev/null 2>&1; then
    echo "Windows setup requires NSIS 3.11 or newer (makensis on PATH)" >&2
    exit 1
fi

payload="dist/pigeon-windows-$arch.exe"
out="dist/aicodex-pigeon-$version-windows-$arch-setup.exe"
if [ ! -f "$payload" ]; then
    echo "missing Windows build: $payload" >&2
    exit 1
fi

stage=$(mktemp -d dist/.pigeon-windows.XXXXXX)
trap 'rm -rf "$stage"' EXIT
cp build/windows/installer.nsi internal/gui/icon-windows.ico LICENSE THIRD_PARTY_NOTICES "$stage/"
cp "$payload" "$stage/pigeon.exe"
(cd "$stage" && makensis -WX -INPUTCHARSET UTF8 "-DVERSION=$version" "-DARCH=$arch" installer.nsi)
mv -f "$stage/aicodex-pigeon-setup.exe" "$out"
printf '  %s\n' "$out"
