#!/usr/bin/env bash
# Fetch the Windows (MSYS2 UCRT64) headers and import libraries that the native
# `mpvgl` renderer needs, so a Linux host with a mingw-w64 GCC can cross-compile it.
# Used by `make wipe-windows-cross` (CI and local). Nothing here is committed or run:
# only headers and import libraries (.dll.a) are extracted, never DLLs.
#
# Usage: scripts/windows-cross-deps.sh [DEST]   prints the prefix directory on stdout.
# DEST defaults to $FRANKENMUX_WINDOWS_DEPS or <user cache dir>/frankenmux/windows-cross.
#
# Packages are fetched by exact filename from the MSYS2 package archive and checked
# against pinned SHA-256 sums. To bump one, download it, run sha256sum, update both.
# The prefix directory name carries a hash of the package list, so changing a pin
# builds a fresh prefix; old ones are left alone (delete DEST to reclaim the space).
set -euo pipefail

BASE=https://repo.msys2.org/mingw/ucrt64
PACKAGES=(
  # filename|SHA-256
  "mingw-w64-ucrt-x86_64-mpv-0.42.0-2-any.pkg.tar.zst|6dfc8a3c7d81218a225619466dc2d533747a10d3b940dbf31c7198a7a3584692"
  "mingw-w64-ucrt-x86_64-glfw-3.5.1-1-any.pkg.tar.zst|c2963b68c534199bb4cf65e4dc6c7984ae6709b36a946290d93994964cd2ec30"
  # Only GL/ and KHR/ are taken from this one (GL/glcorearb.h); the mingw-w64 GCC
  # package supplies the rest of the Windows headers.
  "mingw-w64-ucrt-x86_64-headers-14.0.0.r598.ge3d18511f-1-any.pkg.tar.zst|b3cec87298555a7c6694bd4d421d586d08a1cb47bc5bc76e79602cbf4421d3c9"
)

for tool in curl sha256sum tar zstd; do
  command -v "$tool" >/dev/null || { echo "missing tool: $tool" >&2; exit 1; }
done

dest=${1:-${FRANKENMUX_WINDOWS_DEPS:-${XDG_CACHE_HOME:-$HOME/.cache}/frankenmux/windows-cross}}
mkdir -p "$dest/download"
dest=$(cd "$dest" && pwd)
id=$(printf '%s\n' "${PACKAGES[@]}" | sha256sum | cut -c1-12)
prefix=$dest/prefix-$id

if [[ -f $prefix/.complete ]]; then
  echo "$prefix"
  exit 0
fi

for entry in "${PACKAGES[@]}"; do
  name=${entry%%|*}
  sum=${entry##*|}
  file=$dest/download/$name
  if [[ ! -f $file ]] || ! echo "$sum  $file" | sha256sum -c --status; then
    echo "fetching $name" >&2
    curl --fail --silent --show-error --location --retry 3 --output "$file.part" "$BASE/$name"
    echo "$sum  $file.part" | sha256sum -c --status || { echo "SHA-256 mismatch: $name" >&2; exit 1; }
    mv "$file.part" "$file"
  fi
done

stage=$(mktemp -d "$dest/stage.XXXXXX")
for entry in "${PACKAGES[@]}"; do
  name=${entry%%|*}
  file=$dest/download/$name
  case $name in
    *-headers-*) tar --zstd -xf "$file" -C "$stage" --strip-components=1 ucrt64/include/GL ucrt64/include/KHR ;;
    *) tar --zstd -xf "$file" -C "$stage" --strip-components=1 --exclude='*.dll' --exclude='*.exe' ucrt64/include ucrt64/lib ;;
  esac
done

# The MSYS2 .pc files hard-code /ucrt64 and list dozens of private requirements that
# only matter for static linking. These minimal ones point at the extracted prefix and
# link the same import libraries (-lmpv, -lglfw3) as the laptop build.
mkdir -p "$stage/lib/pkgconfig"
cat >"$stage/lib/pkgconfig/mpv.pc" <<PC
prefix=$prefix
Name: mpv
Description: libmpv import library (MSYS2 UCRT64, cross build)
Version: 2.6.0
Libs: -L\${prefix}/lib -lmpv
Cflags: -I\${prefix}/include
PC
cat >"$stage/lib/pkgconfig/glfw3.pc" <<PC
prefix=$prefix
Name: GLFW
Description: GLFW import library (MSYS2 UCRT64, cross build)
Version: 3.5.1
Libs: -L\${prefix}/lib -lglfw3
Cflags: -I\${prefix}/include
PC

touch "$stage/.complete"
mv "$stage" "$prefix"
echo "$prefix"
