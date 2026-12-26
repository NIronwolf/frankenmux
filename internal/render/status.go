// SPDX-License-Identifier: GPL-3.0-or-later
package render

import (
	"fmt"
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
	"math"
)

// displayStatus describes the committed textures, not the decoders currently
// pumping. Even packet-backed ordinals depend on a landing/serial estimate;
// they are not decoded content IDs. Negative/unknown coverage stays explicit.
// native is the source's own picture rate (a mean when mean is set: its packets
// are not at one constant rate); speed is the rate it plays at.
func displayStatus(side string, s timeline.Source, pts float64, native float64, mean bool, speed float64, speedKnown bool) string {
	index, kind := "?", "CFR EST"
	if len(s.Frames) > 0 {
		kind = "PACKET SERIAL EST"
		if n, ok := s.Frames.At(s.ObservedStart(pts)); ok {
			index = fmt.Sprint(n)
		}
	} else if timeline.Finite(pts) && s.FPS > 0 && timeline.Finite(s.FPS) {
		index = fmt.Sprintf("%.0f", math.Round((pts-s.Start)*s.FPS))
	}
	return fmt.Sprintf("%s PTS %.3f INDEX %s %s%s", side, pts, index, kind, displayRate(native, mean, speed, speedKnown))
}

// placeText is where a side is, in plain words.
func placeText(s timeline.Source, pts, duration float64) string {
	at := math.Max(0, pts)
	if !timeline.Finite(at) {
		at = 0
	}
	ms := int(math.Round(at * 1000))
	text := fmt.Sprintf("%s.%03d", clock(float64(ms/1000), duration), ms%1000)
	if len(s.Frames) > 0 {
		if n, ok := s.Frames.At(s.ObservedStart(pts)); ok {
			text += fmt.Sprintf(", picture %d", n)
		}
	} else if timeline.Finite(pts) && s.FPS > 0 && timeline.Finite(s.FPS) {
		text += fmt.Sprintf(", about picture %.0f", math.Round((pts-s.Start)*s.FPS))
	}
	return text
}

// speedText is said of a side that is not played at its own speed.
func speedText(native float64, mean bool, speed float64, known bool) string {
	fps, playing, effective := rateParts(native, speed, known)
	if !known || math.Abs(speed-1) < 5e-4 {
		return ""
	}
	if effective == "" {
		return "Played at " + playing
	}
	if mean {
		fps = "about " + fps
	}
	return fmt.Sprintf("Played at %s: %s fps become %s", playing, fps, effective)
}

// syncText is how the right side is synced to the left one, in plain words.
func syncText(mode syncMode, a *timeline.FrameAlignment, offset float64, at [2]float64) string {
	switch mode {
	case syncAuto:
		_, offset = a.Map.Span(at[0])
	case syncAnchoredSame, syncAnchoredUnequal:
		return fmt.Sprintf("Synced: %.3f s here is %.3f s on the left", a.Anchors[1], a.Anchors[0])
	default:
		if math.Abs(offset) < 5e-4 {
			return "Not synced: the same time on both sides"
		}
	}
	switch {
	case offset >= 5e-4:
		return fmt.Sprintf("Synced: %.3f s later than the left one", offset)
	case offset <= -5e-4:
		return fmt.Sprintf("Synced: %.3f s earlier than the left one", -offset)
	}
	return "Synced: both at the same time"
}

// rateParts formats a source's native rate, its playback rate, and the rate
// that works out to (native times playback). Unknown parts stay explicit: a
// guessed rate is worse than a question mark.
func rateParts(native, speed float64, speedKnown bool) (fps, playing, effective string) {
	fps, playing = "?", "?"
	if timeline.Finite(native) && native > 0 {
		fps = fmt.Sprintf("%.3f", native)
	}
	if speedKnown && timeline.Finite(speed) && speed > 0 {
		playing = fmt.Sprintf("%.3fx", speed)
		if fps != "?" {
			effective = fmt.Sprintf("%.3f", native*speed)
		}
	}
	return
}

// displayRate is observed configuration, independent of paused state. A mean rate
// (variable-rate packets) says so. It uses
// only the status strip's glyph set, so it reads "25.000 FPS PLAYING 0.959x (= 23.976)".
func displayRate(native float64, mean bool, speed float64, speedKnown bool) string {
	fps, playing, effective := rateParts(native, speed, speedKnown)
	label := "FPS"
	if mean && fps != "?" {
		label = "MEAN FPS"
	}
	text := fmt.Sprintf(" %s %s PLAYING %s", fps, label, playing)
	if effective != "" {
		text += " (= " + effective + ")"
	}
	return text
}

// titleRate is the same readout for the window title: "B 25.000 fps · playing 0.959x (= 23.976)".
func titleRate(side string, native float64, mean bool, speed float64, speedKnown bool) string {
	fps, playing, effective := rateParts(native, speed, speedKnown)
	label := "fps"
	if mean && fps != "?" {
		label = "mean fps"
	}
	text := fmt.Sprintf("%s %s %s · playing %s", side, fps, label, playing)
	if effective != "" {
		text += " (= " + effective + ")"
	}
	return text
}
