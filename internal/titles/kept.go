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

	// Unsettled says what does not count, as another version has it too. That is never saved.
	Unsettled Unsettled `json:"-"`
}

// Unsettled is what several versions of a title have where only one can: the picked picture, the
// default sound track and the default subtitle track. That is so when versions come together
// from two groups. Kept reports it, and what is given back to SetKept with it stays as it is
// until the person has chosen again.
type Unsettled struct{ Picture, Sound, Subtitle bool }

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
	if k.Picture && k.Unsettled.Picture {
		return "Two versions are picked, from two groups of folders, so neither pick counts. Pick one again first"
	}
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

func (k Keep) defaultSound() bool {
	return slices.ContainsFunc(k.Sounds, func(s Sound) bool { return s.Default })
}

func (k Keep) defaultSubtitle() bool {
	return slices.ContainsFunc(k.Subtitles, func(s Subtitle) bool { return s.Default })
}

// unsettledLocked reports of what there are several among the versions of the title of a file
// and those at beside, which are compared with it.
func (l *Library) unsettledLocked(path string, beside []string) Unsettled {
	files := map[string]File{}
	for _, group := range l.groupLocked() {
		here := slices.ContainsFunc(group, func(f File) bool { return f.Path == path })
		for _, f := range group {
			if here || slices.Contains(beside, f.Path) {
				files[f.Path] = f
			}
		}
	}
	var pictures, sounds, subtitles int
	for _, f := range files {
		k := l.keepLocked(shown(f))
		if k.Picture {
			pictures++
		}
		if k.defaultSound() {
			sounds++
		}
		if k.defaultSubtitle() {
			subtitles++
		}
	}
	return Unsettled{pictures > 1, sounds > 1, subtitles > 1}
}

// drop takes away the picked picture, or that a track is the default.
func (k *Keep) drop(picture, sound, subtitle bool) {
	k.Picture = k.Picture && !picture
	for i := range k.Sounds {
		k.Sounds[i].Default = k.Sounds[i].Default && !sound
	}
	for i := range k.Subtitles {
		k.Subtitles[i].Default = k.Subtitles[i].Default && !subtitle
	}
}

// needed is the rule for package cleanup.
func (l *Library) needed(f cleanup.File) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := l.readMarksLocked(); err != nil {
		return errors.New("It cannot be read which versions are kept for the final file")
	}
	k := l.keepLocked(f)
	k.Unsettled = l.unsettledLocked(f.Path, nil)
	if why := k.Reason(); why != "" {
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
		out[i].Unsettled = l.unsettledLocked(p, paths)
		out[i].Unsettled.Picture = out[i].Unsettled.Picture && out[i].Picture
		out[i].Unsettled.Sound = out[i].Unsettled.Sound && out[i].defaultSound()
		out[i].Unsettled.Subtitle = out[i].Unsettled.Subtitle && out[i].defaultSubtitle()
	}
	return out
}

// Chosen is what is kept of each version of one title, which files are. It is quick, for a list
// where another title is selected with every key, but does not know what another window of the
// program has saved since. It can wait for the disk.
func (l *Library) Chosen(files []File) []Keep {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := make([]Keep, len(files))
	var pictures, sounds, subtitles int
	for i, f := range files {
		out[i] = l.keepLocked(shown(f))
		if out[i].Picture {
			pictures++
		}
		if out[i].defaultSound() {
			sounds++
		}
		if out[i].defaultSubtitle() {
			subtitles++
		}
	}
	for i := range out {
		out[i].Unsettled = Unsettled{pictures > 1 && out[i].Picture, sounds > 1 && out[i].defaultSound(), subtitles > 1 && out[i].defaultSubtitle()}
	}
	return out
}

// SetKept saves what is kept of files, by path; an empty Keep lets one go. Files that are
// not in the list are left out. Give all versions that were asked for with Kept. A title has one picture, one default sound track and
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
			u := k.Unsettled
			k.Unsettled = Unsettled{}
			add = append(add, kept{cleanup.Original(f.Path), f.Size, f.Time, k})
			picture = picture || k.Picture && !u.Picture
			sound = sound || k.defaultSound() && !u.Sound
			subtitle = subtitle || k.defaultSubtitle() && !u.Subtitle
		}
		if len(add) == 0 {
			continue
		}
		for at, m := range l.marks {
			for i := range m.Kept {
				k := &m.Kept[i]
				// Only of those that are in this title now, wherever that was saved.
				if slices.ContainsFunc(group, func(f File) bool { return k.is(shown(f)) }) {
					k.drop(picture, sound, subtitle)
				}
			}
			m.Kept = slices.DeleteFunc(m.Kept, func(k kept) bool { return k.empty() })
			l.marks[at] = m
		}
		m := l.marks[key]
		m.Kept = append(m.Kept, add...)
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
