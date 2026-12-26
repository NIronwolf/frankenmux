// SPDX-License-Identifier: GPL-3.0-or-later
package opening

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// The places in the user's own part of the registry. The default program of a file type
// is elsewhere (UserChoice, and the unnamed value of the extension's key) and is
// neither read nor written.
const (
	classes = `Software\Classes`
	progID  = "frankenmux.video"
	appName = "frankenmux"
)

func appKey() (exe, key string, err error) {
	exe, err = os.Executable()
	return exe, classes + `\Applications\` + filepath.Base(exe), err
}

// Register offers this program, where it is now, under "Open with" for videos.
func Register() error {
	exe, app, err := appKey()
	if err != nil {
		return err
	}
	// Windows starts the program itself, without a shell, once for each file.
	command := `"` + exe + `" --open-with "%1"`
	type value struct{ key, name, text string }
	values := []value{
		{app, "FriendlyAppName", appName},
		{app + `\shell\open\command`, "", command},
		{classes + `\` + progID, "", "Video"},
		{classes + `\` + progID + `\Application`, "ApplicationName", appName},
		{classes + `\` + progID + `\shell\open\command`, "", command},
	}
	for _, ext := range Extensions {
		values = append(values, value{app + `\SupportedTypes`, ext, ""}, value{classes + `\` + ext + `\OpenWithProgids`, progID, ""})
	}
	for _, v := range values {
		k, _, err := registry.CreateKey(registry.CURRENT_USER, v.key, registry.SET_VALUE)
		if err != nil {
			return err
		}
		if err := errors.Join(k.SetStringValue(v.name, v.text), k.Close()); err != nil {
			return err
		}
	}
	tellExplorer()
	return nil
}

// Unregister takes back what Register has written and nothing else.
func Unregister() error {
	_, app, err := appKey()
	if err != nil {
		return err
	}
	var errs []error
	for _, key := range []string{
		app + `\SupportedTypes`, app + `\shell\open\command`, app + `\shell\open`, app + `\shell`, app,
		classes + `\` + progID + `\Application`, classes + `\` + progID + `\shell\open\command`, classes + `\` + progID + `\shell\open`,
		classes + `\` + progID + `\shell`, classes + `\` + progID,
	} {
		errs = append(errs, unlessGone(registry.DeleteKey(registry.CURRENT_USER, key)))
	}
	for _, ext := range Extensions {
		key := classes + `\` + ext
		if k, err := registry.OpenKey(registry.CURRENT_USER, key+`\OpenWithProgids`, registry.SET_VALUE); err == nil {
			errs = append(errs, unlessGone(k.DeleteValue(progID)), k.Close())
		} else {
			errs = append(errs, unlessGone(err))
		}
		errs = append(errs, deleteEmpty(key+`\OpenWithProgids`), deleteEmpty(key))
	}
	tellExplorer()
	return errors.Join(errs...)
}

// deleteEmpty deletes a key that holds nothing.
func deleteEmpty(key string) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, key, registry.QUERY_VALUE)
	if err != nil {
		return unlessGone(err)
	}
	s, err := k.Stat()
	if err := errors.Join(err, k.Close()); err != nil || s.ValueCount > 0 || s.SubKeyCount > 0 {
		return err
	}
	return unlessGone(registry.DeleteKey(registry.CURRENT_USER, key))
}

func unlessGone(err error) error {
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	return err
}

// tellExplorer has the menus read the registry again.
func tellExplorer() {
	const assocChanged = 0x08000000 // SHCNE_ASSOCCHANGED
	if f := windows.NewLazySystemDLL("shell32.dll").NewProc("SHChangeNotify"); f.Find() == nil {
		f.Call(assocChanged, 0, 0, 0)
	}
}
