#!/usr/bin/env bash
# Offers bin/frankenmux-wipe under "Open with" for videos, for this user, or takes that
# back:
#
#   scripts/open-with.sh install PROGRAM
#   scripts/open-with.sh remove
#
# A desktop may take a new program for the default where none was chosen by hand. So where
# there was another default before, it is made the chosen one if that happens.
set -euo pipefail

root=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
dir=${XDG_DATA_HOME:-$HOME/.local/share}/applications
entry=$dir/frankenmux.desktop
refresh() { if command -v update-desktop-database >/dev/null; then update-desktop-database -q "$dir"; fi; }

case ${1:-} in
install)
  program=$(realpath -- "${2:?which program?}")
  [[ -x $program ]] || { echo "not a program: $program" >&2; exit 1; }
  command -v xdg-mime >/dev/null || { echo "xdg-mime is missing (package xdg-utils): it keeps your default player" >&2; exit 1; }
  IFS=';' read -ra types < <(sed -n 's/^MimeType=//p' "$root/packaging/frankenmux.desktop")
  declare -A before
  for t in "${types[@]}"; do before[$t]=$(xdg-mime query default "$t" || true); done
  # The old and the new name of a type, which not every program knows to be the same.
  for pair in video/matroska:video/x-matroska video/vnd.avi:video/x-msvideo; do
    new=${pair%:*} old=${pair#*:}
    before[$new]=${before[$new]:-${before[$old]}}
    before[$old]=${before[$old]:-${before[$new]}}
  done
  # Quoted as the Desktop Entry Specification wants it, for any path.
  quoted=${program//\\/\\\\\\\\}
  quoted=${quoted//\"/\\\\\"}
  quoted=${quoted//\`/\\\\\`}
  quoted=${quoted//\$/\\\\\$}
  quoted=\"${quoted//%/%%}\"
  mkdir -p "$dir"
  while IFS= read -r line; do
    [[ $line == Exec=* ]] && line="Exec=$quoted %F"
    printf '%s\n' "$line"
  done <"$root/packaging/frankenmux.desktop" >"$entry"
  refresh
  for t in "${types[@]}"; do
    old=${before[$t]}
    if [[ -n $old && $old != frankenmux.desktop && $(xdg-mime query default "$t" || true) == frankenmux.desktop ]]; then
      xdg-mime default "$old" "$t"
    fi
  done
  echo "installed: $entry"
  ;;
remove)
  rm -f -- "$entry"
  if [[ -d $dir ]]; then refresh; fi
  echo "removed: $entry"
  ;;
*)
  echo "usage: $0 install PROGRAM | remove" >&2
  exit 2
  ;;
esac
