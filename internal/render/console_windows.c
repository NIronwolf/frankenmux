// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl

#include <windows.h>
#include <io.h>
#include <stdio.h>

static int usable(HANDLE h) {
  return h && h != INVALID_HANDLE_VALUE && GetFileType(h) != FILE_TYPE_UNKNOWN;
}

static void print_to(DWORD which, HANDLE had, FILE *f) {
  if (!usable(had)) {
    if (!freopen("CONOUT$", "w", f)) return;
    setvbuf(f, NULL, _IONBF, 0);
    had = (HANDLE)_get_osfhandle(_fileno(f));
  }
  SetStdHandle(which, had);
}

// Built with -H windowsgui the program gets no console, so none opens with its window.
// Started from a terminal it prints there all the same. Redirected output is left as it is.
// This runs before Go looks up its standard handles.
__attribute__((constructor)) static void use_terminal(void) {
  HANDLE out = GetStdHandle(STD_OUTPUT_HANDLE), err = GetStdHandle(STD_ERROR_HANDLE);
  if ((usable(out) && usable(err)) || !AttachConsole(ATTACH_PARENT_PROCESS)) return;
  print_to(STD_OUTPUT_HANDLE, out, stdout);
  print_to(STD_ERROR_HANDLE, err, stderr);
}
