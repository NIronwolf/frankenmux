// SPDX-License-Identifier: GPL-3.0-or-later
package render

// The shortcuts as a keyboard, in the place of the panel. This file has what each key does; keep it
// in step with the list in controls.go. imgui_keyboard.go has the drawing.

// boardKey is a key: its name, what it does on this page, "" for nothing, and its width against that of a letter.
type boardKey struct {
	name, does string
	wide       float32
}

// boardKeys are the rows of the keyboard for what is shown, and those that have a place of their own.
func boardKeys(b barState, alone bool) (rows [][]boardKey, others []boardKey) {
	does := map[string]string{
		"0": "To the start", "-": "Quieter", "=": "Louder", "Q": "Quit", "I": "Info on files", "C": "Hide or show the panel",
		"M": "Sound off, on", "? /": "Shortcuts",
	}
	for i := 1; i <= 9; i++ {
		does[string(rune('0'+i))] = string(rune('0'+i)) + "0 %"
	}
	set := func(more map[string]string) {
		for k, v := range more {
			does[k] = v
		}
	}
	arrows, sideways, shift, del := "", "5 seconds. Shift: 1 minute", "", ""
	page := "Picture panel"
	if !b.manual {
		set(map[string]string{"Space": "Play, pause", ",": "One picture back", ".": "One picture forward", "Tab": "Next panel. Shift: back", "L": "Loupe. Shift: left one", "P": "Pick the best"})
		if b.titles {
			set(map[string]string{"B": "List of titles"})
		}
	}
	switch {
	case b.manual:
		page, sideways, shift = "Sync by hand", "", "With A D J L: one second"
		set(map[string]string{
			"A": "Left one back", "D": "Left one forward", "J": "Right one back", "L": "Right one forward",
			"Enter": "Lock this pair", "Esc": "Leave, as it was", "Y": "Lock this pair",
		})
		if b.rates[0] > 0 {
			set(map[string]string{"S": "At the left rate", "K": "At the right rate"})
		}
	case b.sound, b.subtitles:
		page, arrows, shift = "Sound panel", "Other track", "With F H: 100 ms. Alt: 1 ms"
		set(map[string]string{"T": "Flip the last two", "G": "Keep. Shift: default", "F": "10 ms earlier", "H": "10 ms later", "Backspace": "Remove the nudge"})
		if b.subtitles {
			page = "Subtitles panel"
			set(map[string]string{"O": "Subtitles off"})
		}
	case alone:
		set(map[string]string{"G": "Pick"})
	default:
		arrows, shift, del = "Other version right. Shift: left", "With , . the right one alone", "Mark the right one for deletion"
		set(map[string]string{
			"Y": "Sync by hand. Shift: auto find", "X": "Swap sides", "G": "Pick right. Shift: left",
			"Enter": "These two match (paused)", "Backspace": "Undo the sync",
		})
	}
	does["Shift"] = shift
	key := func(name string, wide float32) boardKey { return boardKey{name, does[name], wide} }
	letters := func(names string) (out []boardKey) {
		for _, r := range names {
			out = append(out, key(string(r), 1))
		}
		return out
	}
	join := func(parts ...[]boardKey) (out []boardKey) {
		for _, p := range parts {
			out = append(out, p...)
		}
		return out
	}
	one := func(name string, wide float32) []boardKey { return []boardKey{key(name, wide)} }
	rows = [][]boardKey{
		join(one("Esc", 1.17), letters("1234567890-="), one("Backspace", 1.66)),
		join(one("Tab", 1.44), letters("QWERTYUIOP"), one("", .5)),
		join(one("", 1.7), letters("ASDFGHJKL"), one("Enter", 2.04)),
		join(one("Shift", 2.2), letters("ZXCVBNM,."), one("? /", 1.24)),
		{{"", "", 1.6}, {"", "", 1.6}, key("Space", 6.4), {page, "", -4.23}}, // The last one is the title.
	}
	add := func(name, does string) {
		if does != "" {
			others = append(others, boardKey{name, does, 1})
		}
	}
	add("← →", sideways)
	add("↑ ↓", arrows)
	if !b.manual {
		add("PgUp PgDn", "Chapter back, forward")
	}
	if !b.manual {
		add("Ctrl+Z", "Undo")
		add("Ctrl+Y", "Redo")
		add("Ctrl+B", "Build final file")
	}
	add("Del", del)
	add("F11", "Full screen")
	if !b.full {
		add("Alt+1 to 3", "Picture at 50, 100, 200 %")
		add("Alt+Enter", "Largest that fits")
	}
	if !b.manual {
		add("Wheel", "Loupe: closer. Ctrl: its size")
	}
	add("Click picture", "Let the split go, or hold it")
	add("Drag anywhere", "Moves the window")
	add("Double click", "Largest window, or back")
	if page == "Picture panel" && !alone {
		add("Drag a card", "Onto a half of the picture")
	}
	return rows, others
}
