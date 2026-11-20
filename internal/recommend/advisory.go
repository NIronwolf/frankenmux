// SPDX-License-Identifier: GPL-3.0-or-later

package recommend

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"gitea.nironwolf.com/nironwolf/frankenmux/internal/media"
)

// AdvisoryNote is the fixed statement that the rows are context.
const AdvisoryNote = "Context only. None of this says which video is better: bitrate, codec, file size, release group and file-name labels are not quality verdicts, and nothing here feeds the proposal."

// durationNoteSeconds is the smallest duration difference that is mentioned.
const durationNoteSeconds = 1.0

// labelPatterns are file-name tokens that are shown as guesses. The name is
// never used for anything else. Order is the order they are shown in.
var labelPatterns = []struct {
	label string
	re    *regexp.Regexp
}{
	{"REMUX", regexp.MustCompile(`(?i)(^|[^a-z0-9])remux($|[^a-z0-9])`)},
	{"BluRay", regexp.MustCompile(`(?i)(^|[^a-z0-9])(blu-?ray|bdrip|brrip)($|[^a-z0-9])`)},
	{"WEB", regexp.MustCompile(`(?i)(^|[^a-z0-9])(web-?dl|webrip|web)($|[^a-z0-9])`)},
	{"HDTV", regexp.MustCompile(`(?i)(^|[^a-z0-9])hdtv($|[^a-z0-9])`)},
	{"DVD", regexp.MustCompile(`(?i)(^|[^a-z0-9])(dvdrip|dvd)($|[^a-z0-9])`)},
	{"x264", regexp.MustCompile(`(?i)(^|[^a-z0-9])(x264|h[. ]?264|avc)($|[^a-z0-9])`)},
	{"x265", regexp.MustCompile(`(?i)(^|[^a-z0-9])(x265|h[. ]?265|hevc)($|[^a-z0-9])`)},
	{"AV1", regexp.MustCompile(`(?i)(^|[^a-z0-9])av1($|[^a-z0-9])`)},
	{"DTS-ES", regexp.MustCompile(`(?i)(^|[^a-z0-9])dts[-. ]?es($|[^a-z0-9])`)},
	{"DTS-HD MA", regexp.MustCompile(`(?i)(^|[^a-z0-9])dts[-. ]?hd[-. ]?ma($|[^a-z0-9])`)},
	{"TrueHD", regexp.MustCompile(`(?i)(^|[^a-z0-9])truehd($|[^a-z0-9])`)},
	{"Atmos", regexp.MustCompile(`(?i)(^|[^a-z0-9])atmos($|[^a-z0-9])`)},
}

var releaseGroup = regexp.MustCompile(`-([A-Za-z0-9]{2,16})$`)

// nameLabels reads advisory labels and a release group from the base name of
// path. The release group is taken only when the name also holds a known label,
// so "Spider-Man.mkv" does not yield a group.
func nameLabels(path string) (labels []string, group string) {
	base := filepath.Base(path)
	base = strings.TrimSuffix(base, filepath.Ext(base))
	for _, lp := range labelPatterns {
		if lp.re.MatchString(base) {
			labels = append(labels, lp.label)
		}
	}
	if len(labels) > 0 {
		if m := releaseGroup.FindStringSubmatch(base); m != nil {
			group = m[1]
		}
	}
	return labels, group
}

func advisory(a, b media.Source) Advisory {
	adv := Advisory{Note: AdvisoryNote}
	va, vb := firstVideo(a), firstVideo(b)
	add := func(topic, x, y string, tag Tag, note string) {
		if x == "" && y == "" {
			return
		}
		adv.Rows = append(adv.Rows, AdvisoryRow{Topic: topic, A: orNotStated(x), B: orNotStated(y), Same: x == y, Tag: tag, Note: note})
	}
	add("video codec", videoCodec(va), videoCodec(vb), TagFact, "")
	add("picture size", pictureSize(va), pictureSize(vb), TagFact, "")
	add("frame rate", frameRate(va), frameRate(vb), TagFact, "")
	add("bit depth", bitDepth(va), bitDepth(vb), TagFact, "")
	add("dynamic range", dynamicRange(va), dynamicRange(vb), TagFact, "")
	add("video bit rate", videoRate(va), videoRate(vb), TagFact, "")
	add("overall bit rate", rate(a.Container.BitRate), rate(b.Container.BitRate), TagFact, "")
	add("file size", size(a.Container.Size), size(b.Container.Size), TagFact, "")
	add("duration", dur(a.Container.Duration), dur(b.Container.Duration), TagFact, durationNote(a, b))
	add("container", clean(a.Container.Format.Or("")), clean(b.Container.Format.Or("")), TagFact, "")

	la, ga := nameLabels(a.Path)
	lb, gb := nameLabels(b.Path)
	add("file-name labels", strings.Join(la, " "), strings.Join(lb, " "), TagHeuristic,
		"Guessed from the file name; not checked against the file."+dtsESNote(la, lb)+codecLabelNote("A", la, va)+codecLabelNote("B", lb, vb))
	add("release group", ga, gb, TagHeuristic, "Guessed from the file name; not a quality statement.")
	return adv
}

// clean replaces control characters, so a name taken from a file cannot carry
// an escape sequence into output.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return '?'
		}
		return r
	}, s)
}

func orNotStated(s string) string {
	if s == "" {
		return "not stated"
	}
	return s
}

func firstVideo(s media.Source) *media.VideoStream {
	if len(s.Video) == 0 {
		return nil
	}
	return &s.Video[0]
}

func videoCodec(v *media.VideoStream) string {
	if v == nil {
		return ""
	}
	c, ok := v.Codec.Get()
	if !ok {
		return ""
	}
	if p, ok := v.Profile.Get(); ok {
		c += " " + p
	}
	return clean(c)
}

func pictureSize(v *media.VideoStream) string {
	if v == nil {
		return ""
	}
	w, ok1 := v.Width.Get()
	h, ok2 := v.Height.Get()
	if !ok1 || !ok2 {
		return ""
	}
	return fmt.Sprintf("%dx%d", w, h)
}

func frameRate(v *media.VideoStream) string {
	if v == nil {
		return ""
	}
	r, ok := v.RealFrameRate.Get()
	if !ok {
		r, ok = v.AvgFrameRate.Get()
	}
	if !ok {
		return ""
	}
	return fmt.Sprintf("%.3f fps", r.Float())
}

func bitDepth(v *media.VideoStream) string {
	if v == nil {
		return ""
	}
	d, ok := v.BitDepth.Get()
	if !ok {
		return ""
	}
	return fmt.Sprintf("%d-bit", d)
}

func dynamicRange(v *media.VideoStream) string {
	if v == nil || v.Color.Class.Kind == "" || v.Color.Class.Kind == media.KindUnknown {
		return ""
	}
	return string(v.Color.Class.Kind)
}

func videoRate(v *media.VideoStream) string {
	if v == nil {
		return ""
	}
	r, ok := v.BitRate.Get()
	if !ok {
		return ""
	}
	return fmt.Sprintf("%d kb/s", r/1000)
}

func rate(o media.Opt[int64]) string {
	if r, ok := o.Get(); ok {
		return fmt.Sprintf("%d kb/s", r/1000)
	}
	return ""
}

func size(o media.Opt[int64]) string {
	n, ok := o.Get()
	if !ok {
		return ""
	}
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.2f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%d B", n)
}

func dur(o media.Opt[float64]) string {
	s, ok := o.Get()
	if !ok {
		return ""
	}
	t := int64(s + 0.5)
	return fmt.Sprintf("%d:%02d:%02d", t/3600, t/60%60, t%60)
}

func durationNote(a, b media.Source) string {
	x, ok1 := a.Container.Duration.Get()
	y, ok2 := b.Container.Duration.Get()
	if !ok1 || !ok2 {
		return ""
	}
	diff := x - y
	if diff < 0 {
		diff = -diff
	}
	if diff < durationNoteSeconds {
		return ""
	}
	return fmt.Sprintf("The durations differ by %.1f s. That can be a different cut or a different frame rate. It is not judged here; check before combining.", diff)
}

// dtsESNote warns when a name says DTS-ES. A name is not evidence of a
// discrete extra channel.
func dtsESNote(la, lb []string) string {
	var who []string
	if slices.Contains(la, "DTS-ES") {
		who = append(who, "A")
	}
	if slices.Contains(lb, "DTS-ES") {
		who = append(who, "B")
	}
	if len(who) == 0 {
		return ""
	}
	return fmt.Sprintf(" The name of %s says DTS-ES. A name is not proof of a discrete extra channel; see the declared channel counts of the audio streams.", strings.Join(who, " and "))
}

// codecLabelNote points out a file-name codec label that the file's own video
// stream does not bear out, which shows why a name is only context.
func codecLabelNote(side string, labels []string, v *media.VideoStream) string {
	if v == nil {
		return ""
	}
	codec, ok := v.Codec.Get()
	if !ok {
		return ""
	}
	codec = strings.ToLower(codec)
	for _, l := range labels {
		switch {
		case l == "x265" && codec != "hevc":
			return fmt.Sprintf(" The name of %s says x265, but the file declares %s.", side, clean(codec))
		case l == "x264" && codec != "h264":
			return fmt.Sprintf(" The name of %s says x264, but the file declares %s.", side, clean(codec))
		case l == "AV1" && codec != "av1":
			return fmt.Sprintf(" The name of %s says AV1, but the file declares %s.", side, clean(codec))
		}
	}
	return ""
}
