// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && optimus

// Driver hint read at process startup. Omit the optimus build tag for the
// default adapter; Windows per-app preferences can override this hint.
__declspec(dllexport) unsigned long NvOptimusEnablement = 1;
__declspec(dllexport) int AmdPowerXpressRequestHighPerformance = 1;
