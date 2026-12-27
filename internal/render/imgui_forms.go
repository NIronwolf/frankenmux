// SPDX-License-Identifier: GPL-3.0-or-later

//go:build cgo && mpvgl && imgui && !imguispike

package render

import (
	"fmt"
	"slices"
	"sync/atomic"

	"github.com/AllenDang/cimgui-go/imgui"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
)

// The forms for a group and for a folder.

// formDrawing is what is in them. Render owner only, but for the atomics.
type formDrawing struct {
	folder   folderForm
	group    groupForm
	field    int  // The number of the text field, which is a new one for another text,
	focus    bool // that is to get the keys,
	onButton bool // and whether a button had them in the last frame.

	path  atomic.Pointer[titles.Folder]
	named atomic.Pointer[titles.Group]
}

func (f *formDrawing) forget() {
	f.folder, f.group, f.focus, f.onButton = folderForm{}, groupForm{}, false, false
}

func enteredForm() titles.Folder {
	if p := titlesShown.forms.path.Load(); p != nil {
		return *p
	}
	return titles.Folder{}
}

func enteredGroup() titles.Group {
	if p := titlesShown.forms.named.Load(); p != nil {
		return *p
	}
	return titles.Group{}
}

const (
	formWide   = 880
	formLabels = 98
)

// formParts is what the forms have in common. store keeps what is in the form, before each click.
type formParts struct {
	o     *overlay
	k     float32
	enter bool // Enter was pressed, and not on a button.
	store func()
}

func (o *overlay) formOf(fresh, busy bool, cancel int, k float32, store func()) formParts {
	l := &titlesShown
	p := formParts{o: o, k: k, store: store}
	pressed := imgui.IsKeyPressedBoolV(imgui.KeyEnter, false) || imgui.IsKeyPressedBoolV(imgui.KeyKeypadEnter, false)
	p.enter = pressed && !fresh && !l.forms.onButton && !l.dropped && !busy
	if !l.dropped && imgui.IsKeyPressedBoolV(imgui.KeyEscape, false) {
		click(cancel)
	}
	l.forms.onButton = false
	return p
}

func (p formParts) label(s string) {
	imgui.SetCursorPosX(16 * p.k)
	imgui.AlignTextToFramePadding()
	text(textBright, s)
	imgui.SameLineV(formLabels*p.k, 0)
}

func (p formParts) button(b barButton, off bool, help string) {
	b.dead = off
	p.store()
	p.o.button(b, 0)
	tip(help)
	titlesShown.forms.onButton = titlesShown.forms.onButton || imgui.IsItemFocused()
}

// input is the text field, wide pixels wide.
func (p formParts) input(name string, value *string, wide float32) {
	f := &titlesShown.forms
	if f.focus {
		f.focus = false
		imgui.SetKeyboardFocusHere()
	}
	from := imgui.CursorScreenPos()
	pushField(p.k)
	imgui.SetNextItemWidth(wide)
	imgui.InputTextWithHint(fmt.Sprint("##text", f.field), "", value, 0, nil)
	popField()
	placed(name, from, imgui.NewVec2(from.X+wide, from.Y+imgui.FrameHeight()))
}

// end is the message, for which there is always room, and the buttons at the lower edge.
func (p formParts) end(problem string, busy bool, remove, cancel, save barButton, removeHelp string) {
	k := p.k
	y := imgui.CursorPosY()
	switch {
	case busy:
		text(textDim, "Looking at the folder...")
	case problem != "":
		notice(true, problem)
	}
	imgui.SetCursorPosY(y + 56*k)
	done := tall(38)
	defer done()
	if remove.key != 0 {
		p.button(remove, busy, removeHelp)
		imgui.SameLine()
	}
	cancel.shortcut, cancel.cap, save.shortcut, save.cap, save.main = "Esc", true, "Enter", true, true
	imgui.SetCursorPosX(imgui.WindowWidth() - 16*k - save.space().X - imgui.CurrentStyle().ItemSpacing().X - cancel.space().X)
	p.button(cancel, false, "")
	imgui.SameLine()
	p.button(save, busy, "")
	if p.enter {
		p.store()
		click(save.key)
	}
}

func (o *overlay) groupDialog(w, h, k float32) {
	l := &titlesShown
	f, in := &l.browseState.group, &l.forms
	if f.id != in.group.id {
		in.group, in.focus, in.onButton = *f, true, false
		in.field++
	}
	if f.problem != in.group.problem {
		in.group.problem, in.focus = f.problem, f.problem != ""
	}
	title, save := "Add a group###group", "Add group"
	if f.ID != "" {
		title, save = "Edit the group###group", "Save"
	}
	o.dialog(title, f.id != 0, formWide, w, h, k, func(fresh bool) {
		k := look.k
		p := o.formOf(fresh, false, keyGroupCancel, k, func() { now := in.group.Group; in.named.Store(&now) })
		done := tall(36)
		p.label("Name")
		p.input("Name", &in.group.Name, imgui.WindowWidth()-(formLabels+16)*k)
		p.label("Type")
		if f.ID != "" { // It never changes.
			text(textBright, kindName(f.Kind))
		} else {
			kinds := make([]string, len(folderKinds))
			for i, kind := range folderKinds {
				kinds[i] = kindName(kind)
			}
			in.group.Kind = folderKinds[o.dropDownList("Type", kinds, max(0, slices.Index(folderKinds, in.group.Kind)), 260*k, k)]
		}
		done()
		imgui.SetCursorPosX(formLabels * k)
		text(textDim, kindMeans(in.group.Kind))
		remove := barButton{label: "Remove from list", key: keyGroupRemove, name: "Group remove"}
		help := "Takes this group off the list. Changes no file."
		if f.folders > 0 {
			help = fmt.Sprintf("Takes this group and its %s off the list. Their files stay where they are.", counted(f.folders, "folder"))
		}
		if f.ID == "" {
			remove.key = 0
		}
		p.end(f.problem, false, remove, barButton{label: "Cancel", key: keyGroupCancel, name: "Group cancel"}, barButton{label: save, key: keyGroupSave, name: "Group save"}, help)
	})
}

func (o *overlay) folderDialog(w, h, k float32) {
	l := &titlesShown
	f, in := &l.browseState.form, &l.forms
	if f.id != in.folder.id {
		in.folder, in.focus, in.onButton = *f, true, false
		in.field++
	}
	if f.given != in.folder.given {
		in.folder.given, in.folder.Path, in.focus = f.given, f.Path, true
		in.field++
	}
	title, save := "Add a folder###form", "Add folder"
	if f.was != "" {
		title, save = "Edit the folder###form", "Save"
	}
	o.dialog(title, f.id != 0, formWide, w, h, k, func(fresh bool) {
		k := look.k
		p := o.formOf(fresh, f.busy, keyFormCancel, k, func() { now := in.folder.Folder; in.path.Store(&now) })
		was := in.folder.Folder
		done := tall(36)
		p.label("Path")
		browse := barButton{label: "Browse...", key: keyBrowseFolder, name: "Browse"}
		wide := imgui.WindowWidth() - (formLabels+16)*k - browse.space().X - imgui.CurrentStyle().ItemSpacing().X
		p.input("Path", &in.folder.Path, wide)
		imgui.SameLine()
		p.button(browse, l.choosing || f.busy, "")
		p.label("Group")
		if len(f.groups) > 0 {
			names := make([]string, len(f.groups))
			for i, g := range f.groups {
				names[i] = g.Name
			}
			at := max(0, slices.IndexFunc(f.groups, func(g titles.Group) bool { return g.ID == in.folder.Group }))
			g := f.groups[o.dropDownList("Group", names, at, wide, k)]
			in.folder.Group, in.folder.Kind = g.ID, g.Kind
		}
		done()
		imgui.SetCursorPosX(formLabels * k)
		from := imgui.CursorScreenPos()
		pushField(k)
		imgui.Checkbox("      Main folder of its group", &in.folder.Main) // The star is in the gap.
		popField()
		star(imgui.WindowDrawList(), from.X+imgui.FrameHeight()+17*k, from.Y+imgui.FrameHeight()/2, 7*k, textBright)
		placed("Main folder", from, imgui.ItemRectMax())
		tip("Files of the group can be moved there. A group has one main folder at most.")
		if p.enter { // It may have changed the box too, if that has the keys.
			in.folder.Folder = was
		}
		remove := barButton{label: "Remove from list", key: keyFormRemove, name: "Form remove"}
		if f.was == "" {
			remove.key = 0
		}
		p.end(f.problem, f.busy, remove, barButton{label: "Cancel", key: keyFormCancel, name: "Form cancel"}, barButton{label: save, key: keyFormAdd, name: "Form add"},
			"Takes this folder off the list. Its files stay where they are.")
	})
}
