#!/usr/bin/env bash
# Build GLFW 3.5.1 with third_party/glfw/drag.patch as a static library, for `make wipe`
# on Linux. Prints the prefix directory on stdout; its lib/pkgconfig has a glfw3.pc.
# Nothing is installed outside build/glfw, and a finished build is used again.
#
# To bump the version, change it and the SHA-256, and the places that name it in the docs.
set -euo pipefail

VERSION=3.5.1
SHA256=ea79bc5feffc254c87291980c2d0bce9acebb68c4983b79f961dcd2cb8a611a0
URL=https://github.com/glfw/glfw/releases/download/$VERSION/glfw-$VERSION.zip

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
patch=$root/third_party/glfw/drag.patch
dest=$root/build/glfw
# The name carries a hash of what goes in: a changed patch gives a new directory, and
# with it new linker flags (CGO_LDFLAGS in the Makefile), so Go links again.
id=$(cat "$patch" "${BASH_SOURCE[0]}" | sha256sum | cut -c1-12)
prefix=$dest/$VERSION-$id

if [[ -f $prefix/.complete ]]; then
  echo "$prefix"
  exit 0
fi
for tool in curl sha256sum cmake patch wayland-scanner cc; do
  command -v "$tool" >/dev/null || { echo "missing tool: $tool (see docs/build.md)" >&2; exit 1; }
done

mkdir -p "$dest"
archive=$dest/glfw-$VERSION.zip
if ! echo "$SHA256  $archive" | sha256sum -c --status 2>/dev/null; then
  echo "fetching GLFW $VERSION" >&2
  curl --fail --silent --show-error --location --retry 3 --output "$archive.part" "$URL"
  echo "$SHA256  $archive.part" | sha256sum -c --status || { echo "SHA-256 mismatch: $URL" >&2; exit 1; }
  mv "$archive.part" "$archive"
fi

stage=$(mktemp -d "$dest/stage.XXXXXX")
trap 'rm -rf "$stage"' EXIT
(cd "$stage" && cmake -E tar xf "$archive")
patch --silent --directory="$stage/glfw-$VERSION" --strip=1 <"$patch"
{
  cmake -S "$stage/glfw-$VERSION" -B "$stage/build" -DCMAKE_BUILD_TYPE=Release \
    -DCMAKE_INSTALL_PREFIX="$prefix" -DCMAKE_INSTALL_LIBDIR=lib -DCMAKE_POSITION_INDEPENDENT_CODE=ON \
    -DBUILD_SHARED_LIBS=OFF -DGLFW_BUILD_WAYLAND=ON -DGLFW_BUILD_X11=ON \
    -DGLFW_BUILD_EXAMPLES=OFF -DGLFW_BUILD_TESTS=OFF -DGLFW_BUILD_DOCS=OFF
  cmake --build "$stage/build" --parallel
  cmake --install "$stage/build"
} >"$dest/build.log" 2>&1 || { tail -n 20 "$dest/build.log" >&2; echo "GLFW did not build; see $dest/build.log and docs/build.md for the packages it needs" >&2; exit 1; }
# A static library needs its private libraries named too, and Go asks pkg-config without --static.
sed -i 's/^Libs: .*/& -lrt -lm -ldl/' "$prefix/lib/pkgconfig/glfw3.pc"
# Its notice travels with the library.
cp "$stage/glfw-$VERSION/LICENSE.md" "$prefix/"
touch "$prefix/.complete"
echo "$prefix"
