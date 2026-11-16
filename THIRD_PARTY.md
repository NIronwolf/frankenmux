# Third-party components

## Go modules

All are GPL-3.0-compatible ([ADR 0001](docs/decisions/0001-license.md)). They arrive with
`modernc.org/sqlite`, the pure-Go SQLite driver behind the probe cache and the local stores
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

## Bundled binaries

Windows releases will bundle libmpv and FFmpeg. Record each binary's version, build source, license text, and source offer or link here as required by [ADR 0001](docs/decisions/0001-license.md).

## Test media

Record synthetic or openly licensed test media and any required attribution here.
