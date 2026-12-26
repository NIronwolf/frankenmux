// SPDX-License-Identifier: GPL-3.0-or-later

package titles

import (
	"cmp"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strings"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cleanup"
)

// Keep is what the person keeps of one version for the final file. As long as that is
// anything, the version can be neither marked nor deleted (ADR 0005, point 7).
//
// Once the final file is built, checked and in its place, SetKept with empty ones for all
// versions of the title lets them go.
type Keep struct {
	Picture   bool       `json:"picture,omitempty"`
	Sounds    []Sound    `json:"sounds,omitempty"`
	Subtitles []Subtitle `json:"subtitles,omitempty"`

	// Commentary is what the person said about sound tracks, kept or not: whether this one,
	// from 0, is a commentary. It alone keeps nothing.
	Commentary map[int]bool `json:"commentary,omitempty"`
}

// Sound is a kept sound track.
type Sound struct {
	Index   int  `json:"index"`           // Which of the file's sound tracks, from 0.
	Nudge   int  `json:"nudge,omitempty"` // Milliseconds that it was moved by hand.
	Default bool `json:"default,omitempty"`
}

// Subtitle is a kept subtitle track.
type Subtitle struct {
	Index   int    `json:"index"`           // Which of the subtitle tracks of the video, or of File, from 0.
	File    string `json:"file,omitempty"`  // The separate file it is in; "" for the video itself.
	Nudge   int    `json:"nudge,omitempty"` // Milliseconds that it was moved by hand.
	Default bool   `json:"default,omitempty"`
}

func (k Keep) clone() Keep {
	k.Sounds, k.Subtitles, k.Commentary = slices.Clone(k.Sounds), slices.Clone(k.Subtitles), maps.Clone(k.Commentary)
	return k
}

// Same reports whether the same is kept, in whatever order, and the kept sound tracks are
// commentaries or not as before.
func (k Keep) Same(o Keep) bool {
	k, o = k.clone(), o.clone()
	for _, x := range []Keep{k, o} {
		slices.SortFunc(x.Sounds, func(a, b Sound) int { return cmp.Compare(a.Index, b.Index) })
		slices.SortFunc(x.Subtitles, func(a, b Subtitle) int {
			return cmp.Or(cmp.Compare(a.File, b.File), cmp.Compare(a.Index, b.Index))
		})
	}
	for _, s := range k.Sounds {
		is, said := k.Commentary[s.Index]
		if was, before := o.Commentary[s.Index]; is != was || said != before {
			return false
		}
	}
	return k.Picture == o.Picture && slices.Equal(k.Sounds, o.Sounds) && slices.Equal(k.Subtitles, o.Subtitles)
}

// empty is that there is nothing to save.
func (k Keep) empty() bool { return k.Reason() == "" && len(k.Commentary) == 0 }

// Reason is why the version cannot be marked, "" if nothing is kept of it.
func (k Keep) Reason() string {
	var what []string
	are := "is"
	if k.Picture {
		what = append(what, "picture")
	}
	if len(k.Sounds) > 0 {
		what = append(what, "sound")
	}
	if len(k.Subtitles) > 0 {
		what, are = append(what, "subtitles"), "are"
	}
	n := len(what)
	if n == 0 {
		return ""
	}
	if n > 1 {
		are = "are"
		what = []string{strings.Join(what[:n-1], ", "), what[n-1]}
	}
	return "Its " + strings.Join(what, " and ") + " " + are + " kept for the final file. Take that back first, or build the file"
}

// kept is a Keep as it is saved. The file is that one only as long as it has not changed.
type kept struct {
	Path string `json:"path"` // Without a mark for deletion.
	Size int64  `json:"size"`
	Time int64  `json:"time"`
	Keep
}

// is also knows a file that another program, such as Radarr, has given a new name: its size
// and time are the same, and there is nothing under the old name. A copy next to the kept
// file is not that file.
func (k kept) is(f cleanup.File) bool {
	if k.Size != f.Size || k.Time != f.Time {
		return false
	}
	if k.Path == cleanup.Original(f.Path) {
		return true
	}
	_, err := os.Lstat(k.Path)
	return errors.Is(err, fs.ErrNotExist)
}

// readMarksLocked takes in what another window may have saved since.
func (l *Library) readMarksLocked() error {
	now := map[string]mark{}
	b, err := os.ReadFile(l.marksPath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err == nil {
		err = json.Unmarshal(b, &now)
	}
	if err == nil {
		maps.Copy(l.marks, now)
	}
	return err
}

// keepLocked is what is kept of a file. It goes through all titles: a file can have come
// to another one since, by a new name or folder.
func (l *Library) keepLocked(f cleanup.File) Keep {
	for _, m := range l.marks {
		for _, k := range m.Kept {
			if k.is(f) {
				return k.Keep.clone()
			}
		}
	}
	return Keep{}
}

// needed is the rule for package cleanup.
func (l *Library) needed(f cleanup.File) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.readMarksLocked(); err != nil {
		return errors.New("It cannot be read which versions are kept for the final file")
	}
	if why := l.keepLocked(f).Reason(); why != "" {
		return errors.New(why)
	}
	return nil
}

// Kept is what is kept of each of these files, as far as they are in the list and have not
// changed. Call Check before.
func (l *Library) Kept(paths []string) []Keep {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.readMarksLocked(); err != nil {
		l.o.Warn(l.marksPath() + ": " + err.Error())
	}
	out := make([]Keep, len(paths))
	for i, p := range paths {
		for _, f := range l.folders {
			if file, ok := f.files[p]; ok {
				out[i] = l.keepLocked(shown(file))
			}
		}
	}
	return out
}

// SetKept saves what is kept of files, by path; an empty Keep lets one go. Files that are
// not in the list are left out. A title has one picture, one default sound track and
// one default subtitle track, so these replace those of its other versions.
func (l *Library) SetKept(files map[string]Keep) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.readMarksLocked(); err != nil {
		l.o.Warn(l.marksPath() + ": " + err.Error())
	}
	l.setKeptLocked(files)
}

// LetGo lets the files go that still have the same kept of them as was. What was changed since
// stays, and changed reports that.
func (l *Library) LetGo(was map[string]Keep) (changed bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.readMarksLocked(); err != nil {
		l.o.Warn(l.marksPath() + ": " + err.Error())
	}
	free := map[string]Keep{}
	for _, f := range l.folders {
		for p, k := range was {
			file, ok := f.files[p]
			if !ok {
				continue
			}
			now := l.keepLocked(shown(file))
			if now.Same(k) {
				free[p] = Keep{Commentary: now.Commentary}
			} else if now.Reason() != "" {
				changed = true
			}
		}
	}
	l.setKeptLocked(free)
	return changed
}

func (l *Library) setKeptLocked(files map[string]Keep) {
	named := map[string]bool{}
	var listed []cleanup.File
	for p := range files {
		named[cleanup.Original(p)] = true
		for _, f := range l.folders {
			if file, ok := f.files[p]; ok {
				listed = append(listed, shown(file))
			}
		}
	}
	old := func(k kept) bool { return named[k.Path] || slices.ContainsFunc(listed, k.is) }
	for key, m := range l.marks {
		m.Kept = slices.DeleteFunc(slices.Clone(m.Kept), old)
		l.marks[key] = m
	}
	for key, group := range l.groupLocked() {
		var add []kept
		picture, sound, subtitle := false, false, false
		for _, f := range group {
			k := files[f.Path]
			if k.empty() || slices.ContainsFunc(add, func(a kept) bool { return a.Path == cleanup.Original(f.Path) }) {
				continue
			}
			k = k.clone()
			add = append(add, kept{cleanup.Original(f.Path), f.Size, f.Time, k})
			picture = picture || k.Picture
			sound = sound || slices.ContainsFunc(k.Sounds, func(s Sound) bool { return s.Default })
			subtitle = subtitle || slices.ContainsFunc(k.Subtitles, func(s Subtitle) bool { return s.Default })
		}
		if len(add) == 0 {
			continue
		}
		m := l.marks[key]
		for i := range m.Kept {
			k := &m.Kept[i]
			k.Picture = k.Picture && !picture
			for j := range k.Sounds {
				k.Sounds[j].Default = k.Sounds[j].Default && !sound
			}
			for j := range k.Subtitles {
				k.Subtitles[j].Default = k.Subtitles[j].Default && !subtitle
			}
		}
		m.Kept = append(slices.DeleteFunc(m.Kept, func(k kept) bool { return k.empty() }), add...)
		l.marks[key] = m
	}
	l.save(l.marksPath(), l.marks)
}

// follow has what is kept of a file go with it to its new place.
func (l *Library) follow(from, to cleanup.File) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.readMarksLocked(); err != nil {
		l.o.Warn(l.marksPath() + ": " + err.Error())
	}
	found := false
	for _, m := range l.marks {
		for i, k := range m.Kept {
			if k.is(from) {
				m.Kept[i] = kept{to.Path, to.Size, to.Time, k.Keep}
				found = true
			}
		}
	}
	if found {
		l.save(l.marksPath(), l.marks)
	}
}
