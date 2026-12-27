# Third-party components

## Go modules

All are GPL-3.0-compatible ([ADR 0001](docs/decisions/0001-license.md)). Apart from the two of the
[choosers](#system-choosers) they arrive with `modernc.org/sqlite`, the pure-Go SQLite driver behind the probe cache and the local stores
([ADR 0003](docs/decisions/0003-local-persistence.md)). Each license file was read in the module
cache; `make licenses` re-checks them on every `make check`.

Compiled into the `frankenmux` binary:

| Module | Version | License | Notes |
| --- | --- | --- | --- |
| modernc.org/sqlite | v1.62.0 | BSD-3-Clause | Embeds SQLite 3.54.1 (public domain), transpiled to Go in `modernc.org/sqlite/lib`. |
| modernc.org/libc | v1.80.1 | BSD-3-Clause | Bundles code derived from musl libc (MIT, see below) and other permissive notices. |
| modernc.org/memory | v1.12.1 | BSD-3-Clause | Also carries a BSD-2-Clause notice from `edsrzf/mmap-go` (`LICENSE-MMAP-GO`). |
| modernc.org/mathutil | v1.7.1 | BSD-3-Clause | `go-licenses` cannot classify it: the LICENSE is BSD-3-Clause text under a non-standard header ("The mathutil Authors"). Read by hand. `make licenses` ignores exactly this module at exactly this version and fails on any other version. |
| github.com/dustin/go-humanize | v1.1.0 | MIT | |
| github.com/google/uuid | v1.6.0 | BSD-3-Clause | |
| github.com/remyoudompheng/bigfft | v0.0.0-20230129092748-24d4a6f8daec | BSD-3-Clause | |
| golang.org/x/sys | v0.49.0 | BSD-3-Clause | |
| github.com/mattn/go-isatty | v0.0.24 | MIT | Windows and macOS builds only. |
| github.com/ncruces/go-strftime | v1.1.0 | MIT | Windows and macOS builds only. |

Inherited notices (from `modernc.org/libc`'s `LICENSE-3RD-PARTY.md`, which the module cache and the
module's source repository carry in full):

- **musl libc**: MIT, Copyright © 2005-2020 Rich Felker, et al. Parts of musl are under other
  permissive licenses listed in that file (BSD-2-Clause, public domain, MIT-style).
- **Go** (BSD-3-Clause, Copyright (c) 2009 The Go Authors), **go-netdb** (MIT) and **NixOS/nixpkgs** (MIT).
- **SQLite**: public domain; the dedication is in `modernc.org/sqlite/LICENSE-SQLITE`.

A binary release that includes the SQLite driver must ship these notices: the `LICENSE` of each module
above, plus `LICENSE-3RD-PARTY.md` of `modernc.org/libc` and of `modernc.org/sqlite` (the latter classifies
every transitive component).

In the module graph but not compiled into anything we build: `github.com/hashicorp/golang-lru/v2`
(MPL-2.0, which is also GPL-3.0-compatible), `github.com/google/pprof` (Apache-2.0) and the `modernc.org`
code generators. `go-licenses` does not report them because no package of theirs is built.

## System choosers

The player opens the system's folder and file choosers with these (`internal/chooser`):

| Module | Version | License | Notes |
| --- | --- | --- | --- |
| github.com/ncruces/zenity | v0.10.15 | MIT | Copyright (c) 2019-2026 Nuno Cruces. On Windows it calls the native dialogs. On Linux it starts the `zenity` program, which is not part of ours. |
| golang.org/x/image | v0.44.0 | BSD-3-Clause | Only its table of color names. |

A binary release must ship the `LICENSE` of both. In the module graph for zenity's own build scripts, and not compiled into anything we build:
`github.com/akavel/rsrc`, `github.com/dchest/jsmin`, `github.com/josephspurrier/goversioninfo` and `github.com/randall77/makefat`.
The licence of `jsmin` ("for Good, not Evil") is not GPL-compatible, so it must stay out of our builds; `make licenses` fails if it is ever in one.

## Dear ImGui (buttons in the window)

The normal player build (tags `mpvgl,imgui`) links cimgui-go v1.6.1, Dear ImGui (including the default
Proggy fonts), cimgui and the Dear ImGui OpenGL3 backend. They use MIT terms.
Dear ImGui also includes stb code under public-domain or MIT terms. The GLFW
platform adapter has a callback table declaration from cimgui-go's
`cwrappers/cimgui.h`. GLFW has its own section below.

Copyright (c) 2022 Allen Dang
Copyright (c) 2015 Stephan Dilly
Copyright (c) 2014-2026 Omar Cornut

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.

## Fonts

The normal player build has these in the program (`internal/render/fonts`, with their license texts).
All are under the SIL Open Font License 1.1, which allows them inside a GPL program.

| Font | Authors | Source | What we changed |
| --- | --- | --- | --- |
| Grenze | Copyright 2019, The Grenze Project Authors | github.com/Omnibus-Type/Grenze | Two weights taken out of the variable font, digits of equal width, tables that we do not need removed |
| National Park | Copyright 2025 The National Park Project Authors | github.com/benhoepner/National-Park | The same with four weights, and one with only the digit 1 |
| Routed Gothic | Copyright (c) 2017, Darren Embry, with Reserved Font Name Routed Gothic | webonastick.com/fonts/routed-gothic | Nothing. The name is reserved, so a changed file could not keep it; the program takes the digit 1 from National Park when it draws |

`scripts/fonts.py` makes the changed files. `make license` fails if a font is there without its license text.
A binary release must ship the three license texts; `scripts/windows-app.ps1` copies them.

## GLFW

zlib licence, which is GPL-compatible. `make wipe` on Linux links an **altered** GLFW 3.5.1 statically: the official source plus
`third_party/glfw/drag.patch`, which adds the functions `glfwDragWaylandWindow` and `glfwSetWaylandWindowParent`, gives the place of a drop on Wayland, and leaves the choice of the display for full screen to the desktop there. The patch and the added code are marked as
a change by this project. Only the patch is in this repository. Other builds use the system's or MSYS2's unaltered GLFW.
A release must ship this notice and say that its GLFW is altered.

Copyright (c) 2002-2006 Marcus Geelnard
Copyright (c) 2006-2019 Camilla Löwy

This software is provided 'as-is', without any express or implied
warranty. In no event will the authors be held liable for any damages
arising from the use of this software.

Permission is granted to anyone to use this software for any purpose,
including commercial applications, and to alter it and redistribute it
freely, subject to the following restrictions:

1. The origin of this software must not be misrepresented; you must not
   claim that you wrote the original software. If you use this software
   in a product, an acknowledgment in the product documentation would
   be appreciated but is not required.

2. Altered source versions must be plainly marked as such, and must not
   be misrepresented as being the original software.

3. This notice may not be removed or altered from any source
   distribution.

## Bundled binaries

`scripts/windows-app.ps1` puts libmpv, FFmpeg and their DLLs from MSYS2 beside the program, with `licenses/packages.txt` for the versions, sources and licenses. Nothing of it is in this repository apart from license texts in `packaging/licenses`. Windows releases will bundle libmpv and FFmpeg. Record each binary's version, build source, license text, and source offer or link here as required by [ADR 0001](docs/decisions/0001-license.md).

## Test media

Record synthetic or openly licensed test media and any required attribution here.
