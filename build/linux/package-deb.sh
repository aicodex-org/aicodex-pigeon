#!/bin/sh
# Assemble a Debian package from a matching native desktop build.
set -eu
umask 022
export LC_ALL=C

fail() {
    printf 'package-deb: %s\n' "$*" >&2
    exit 1
}

[ "$#" -eq 3 ] || fail 'usage: sh build/linux/package-deb.sh <desktop-binary> <version> <amd64|arm64>'
binary=$1
version=$2
arch=$3

case $arch in
    amd64) machine='Advanced Micro Devices X86-64' ;;
    arm64) machine='AArch64' ;;
    *) fail "unsupported architecture $arch" ;;
esac
printf '%s\n' "$version" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+$' || fail 'version must be x.y.z'
[ "$(uname -s)" = Linux ] || fail 'build the desktop package on Debian or Ubuntu'
for tool in dpkg dpkg-deb dpkg-shlibdeps readelf; do
    command -v "$tool" >/dev/null || fail "missing $tool (install dpkg-dev and binutils)"
done
[ "$(dpkg --print-architecture)" = "$arch" ] || fail "building for $arch requires a matching Linux build environment"
[ -f "$binary" ] || fail "desktop binary not found: $binary"

elf=$(readelf -h -d -- "$binary") || fail "invalid ELF desktop binary: $binary"
printf '%s\n' "$elf" | grep -Eq "^[[:space:]]*Machine:[[:space:]]+$machine\$" || fail "ELF machine does not match $arch"
for lib in libgtk-3.so.0 libwebkit2gtk-4.1.so.0; do
    printf '%s\n' "$elf" | grep -Fq "[$lib]" || fail "desktop binary is missing its $lib link dependency"
done

repo=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
dist=$repo/dist
mkdir -p -- "$dist"
stage=$(mktemp -d "$dist/.aicodex-pigeon-deb.XXXXXX")
trap 'rm -rf -- "$stage"' EXIT
trap 'exit 1' HUP INT TERM

root=$stage/debian/aicodex-pigeon
doc=usr/share/doc/aicodex-pigeon
install -D -m 0755 -- "$binary" "$root/usr/bin/pigeon"
install -D -m 0644 -- "$repo/build/linux/pigeon.desktop" "$root/usr/share/applications/pigeon.desktop"
install -D -m 0644 -- "$repo/internal/gui/icon-256.png" "$root/usr/share/icons/hicolor/256x256/apps/pigeon.png"
install -D -m 0644 -- "$repo/LICENSE" "$root/$doc/copyright"
install -D -m 0644 -- "$repo/THIRD_PARTY_NOTICES" "$root/$doc/THIRD_PARTY_NOTICES"

# Resolve library names and minimum versions on the same distro that linked
# the desktop executable. GTK package names may vary across Debian suites.
mkdir -p -- "$root/DEBIAN"
cat >"$stage/debian/control" <<'EOF'
Source: aicodex-pigeon
Section: utils
Priority: optional
Maintainer: AICodex <aicodex-org@users.noreply.github.com>

Package: aicodex-pigeon
Architecture: any
Depends: ${shlibs:Depends}
Description: Local AI gateway for agents
EOF
shlibs=$(cd -- "$stage" && dpkg-shlibdeps -O -e debian/aicodex-pigeon/usr/bin/pigeon)
depends=$(printf '%s\n' "$shlibs" | sed -n 's/^shlibs:Depends=//p')
[ -n "$depends" ] || fail 'no shared library dependencies were resolved'
cat >"$root/DEBIAN/control" <<EOF
Package: aicodex-pigeon
Version: $version
Architecture: $arch
Section: utils
Priority: optional
Maintainer: AICodex <aicodex-org@users.noreply.github.com>
Depends: $depends, ca-certificates, hicolor-icon-theme, xdg-utils
Homepage: https://github.com/aicodex-org/aicodex-pigeon
Description: Local AI gateway for agents
 Manage provider accounts and models in a desktop app and route agent
 requests through a local gateway.
EOF

archive="aicodex-pigeon-$version-linux-$arch.deb"
dpkg-deb --root-owner-group --build "$root" "$stage/$archive"
mv -fT -- "$stage/$archive" "$dist/$archive"
printf '  %s\n' "dist/$archive"
