// SPDX-License-Identifier: GPL-3.0-or-later
package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/buildinfo"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/cache"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/opening"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/radarr"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/render"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/settings"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/store"
	timeline "gitea.nironwolf.com/nironwolf/frankenmux/internal/sync"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/testmedia"
	"gitea.nironwolf.com/nironwolf/frankenmux/internal/titles"
	"math"
	"os"
	"path/filepath"
)

func main() {
	if e := render.Main(run); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}

func run() error {
	var o render.Options
	var fixture, scratch string
	var fixtureVisual, noAutoSync bool
	var minutes float64
	var alignment timeline.FrameAlignment
	alignment.Anchors = [2]float64{math.NaN(), math.NaN()}
	flag.StringVar(&o.HWDec, "hwdec", "no", "decoder selection: no (software baseline) or auto (opt-in hardware with software fallback)")
	flag.BoolVar(&o.Diag, "diag", false, "print dependency diagnostics")
	flag.BoolVar(&o.Debug, "debug", false, "print all effective mpv options for both cores")
	flag.BoolVar(&o.Measure, "measure", false, "hidden-window synthetic measurement")
	flag.Float64Var(&o.Duration, "auto-exit", 0, "exit after seconds (measurement defaults to 60)")
	flag.StringVar(&fixture, "fixture", "1080", "synthetic pair: 1080, 4k10, visual_sync, mixed (A 24 fps / B 25 fps, same 70 s timeline) retimed (same pictures, A 23.976 / B 25 fps; implies --compare-identity and cadence alignment), pan (60 fps, a fast white bar on black for judging tearing by eye), long (low-entropy shot list, A 24 / B 25 fps, same timeline) long2398 (A 23.976 / B 24 fps) or sync_pop (one white picture and a tone of the same length every second, at eight picture rates, for measuring picture against sound). Naming a fixture without --measure opens it in an interactive window; press Space to play")
	flag.BoolVar(&fixtureVisual, "fixture-visual-sync", false, "draw the visual-sync pattern (blue/yellow alternating every picture, lower half red every other second) into the 1080, mixed and retimed fixtures, for judging sync by eye")
	flag.Float64Var(&minutes, "fixture-minutes", 30, "length of the long and long2398 fixtures in minutes (at most 180)")
	flag.BoolVar(&o.IdentityCorrespondence, "compare-identity", false, "measurement: score pairs by encoded frame ID instead of the PTS oracle (retimed or re-encoded content)")
	flag.IntVar(&o.ReadbackEvery, "readback-every", 1, "measurement: read back identities every N presents during timed playback (controls always read back)")
	flag.StringVar(&scratch, "scratch", "", "retain generated measurement fixtures in this scratch directory")
	flag.IntVar(&o.Width, "width", 0, "window width; with height (default: the picture at 100% of A or the largest that fits; 1280x720 with --measure)")
	flag.IntVar(&o.Height, "height", 0, "window height; with width")
	flag.BoolVar(&o.Visible, "visible", false, "show measurement window")
	flag.BoolVar(&o.Fullscreen, "fullscreen", false, "start fullscreen")
	flag.BoolVar(&o.ResizeStress, "resize-stress", false, "resize periodically during playback")
	flag.BoolVar(&o.RepairStress, "repair-stress", false, "measurement: inject one follower offset to exercise repair")
	var vsync, configDir string
	flag.StringVar(&vsync, "vsync", "", "window swap interval for this run; overrides the comparison.vsync setting (default: the setting, else auto): auto (on for Windows, off elsewhere), on (wait for vertical blank; parks the render owner per swap), off (does not request a vertical-blank wait; may tear) or adaptive (tear only when late; on where unsupported)")
	flag.StringVar(&configDir, "config-dir", "", "config directory whose settings.json holds comparison.vsync (default: the OS per-user config directory; env FRANKENMUX_CONFIG_DIR)")
	flag.BoolVar(&o.Profile, "profile", false, "print aggregate render-loop timings on exit")
	flag.BoolVar(&o.FullscreenStress, "fullscreen-stress", false, "toggle fullscreen every three playback seconds")
	flag.BoolVar(&o.StartPaused, "start-paused", false, "keep paused with --auto-exit")
	flag.Float64Var(&o.ContentOffsets[0], "offset-a", 0, "content time at A local PTS zero")
	flag.Float64Var(&o.ContentOffsets[1], "offset-b", 0, "content time at B local PTS zero")
	flag.IntVar(&o.IdentityOrigins[0], "identity-a", 0, "measurement: first encoded source frame ID in A")
	flag.IntVar(&o.IdentityOrigins[1], "identity-b", 0, "measurement: first encoded source frame ID in B")
	flag.BoolVar(&o.NoFullScan, "no-full-scan", false, "do not run the background full packet scan: rates stay as measured by the quick sampled check, and exact stepping, the measurement oracle and dropped-picture positions are unavailable")
	flag.BoolVar(&noAutoSync, "no-auto-sync", false, "do not find out how the two files line up when they are opened; the arrow and step keys then move A alone")
	flag.Float64Var(&o.IndexDelay, "index-delay", 0, "diagnostic: delay packet-index installation in seconds")
	flag.Var(timeline.RateFlag(&alignment.Cadences[0]), "aligned-fps-a", "explicit A cadence: same unedited ordered pictures; requires B cadence and both anchors; decimal or N/D, 23.976/29.97/59.94 mean 24000/1001 etc.")
	flag.Var(timeline.RateFlag(&alignment.Cadences[1]), "aligned-fps-b", "explicit B cadence; mutually exclusive with aligned-fps; decimal or N/D, 23.976/29.97/59.94 mean 24000/1001 etc.")
	flag.Var(timeline.RateFlag(&alignment.FPS), "aligned-fps", "explicit assertion: constant content cadence with no edits (requires both frame anchors); decimal or N/D, 23.976/29.97/59.94 mean 24000/1001 etc.")
	flag.Float64Var(&alignment.Anchors[0], "aligned-frame-a", math.NaN(), "local PTS of an explicitly identified corresponding picture in A")
	flag.Float64Var(&alignment.Anchors[1], "aligned-frame-b", math.NaN(), "local PTS of that corresponding picture in B")
	var openWith, register, unregister, version bool
	flag.BoolVar(&version, "version", false, "print the version and exit")
	flag.BoolVar(&openWith, "open-with", false, "for the \"Open with\" menu of Windows, which starts the program once for each file: files that come within about a second share one window")
	flag.BoolVar(&register, "register-open-with", false, "Windows: offer this program under \"Open with\" for videos, for this user; the default player stays as it is")
	flag.BoolVar(&unregister, "unregister-open-with", false, "Windows: take that back")
	flag.Parse()
	switch {
	case version:
		fmt.Println("frankenmux", buildinfo.Version)
		return nil
	case register:
		return opening.Register()
	case unregister:
		return opening.Unregister()
	}
	files := flag.Args()
	if openWith {
		dir, err := cache.ResolveDir("")
		mine := true
		if err == nil {
			files, mine, err = opening.Gather(filepath.Join(dir, "opening"), files, opening.Quiet)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "frankenmux: files opened together may get a window each:", err)
		}
		if !mine {
			return nil // Another process shows them.
		}
	}
	files = opening.Expand(files)
	alignmentRequested, fixtureRequested, vsyncRequested, offsetRequested := false, false, false, false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "vsync" {
			vsyncRequested = true
		}
		if f.Name == "offset-a" || f.Name == "offset-b" {
			offsetRequested = true
		}
		if f.Name == "fixture" || f.Name == "fixture-visual-sync" {
			fixtureRequested = true
		}
		if f.Name == "aligned-fps-a" || f.Name == "aligned-fps-b" || f.Name == "aligned-fps" || f.Name == "aligned-frame-a" || f.Name == "aligned-frame-b" {
			alignmentRequested = true
		}
	})
	o.OffsetsGiven = offsetRequested
	if alignmentRequested {
		if err := alignment.Validate([2]timeline.Source{}); err != nil {
			return err
		}
		o.FrameAlignment = &alignment
	}
	for _, offset := range o.ContentOffsets {
		if math.IsNaN(offset) || math.IsInf(offset, 0) {
			return fmt.Errorf("content offset must be finite")
		}
	}
	if o.Width != 0 || o.Height != 0 || o.Measure { // A size of one side alone keeps the usual other one.
		o.Width, o.Height = cmp.Or(o.Width, 1280), cmp.Or(o.Height, 720)
	}
	if o.Width != 0 && (o.Width < 80 || o.Height < 40) {
		return fmt.Errorf("window too small")
	}
	o.CanvasWidth, o.CanvasHeight = 1280, 720
	if o.IndexDelay < 0 || math.IsNaN(o.IndexDelay) || math.IsInf(o.IndexDelay, 0) {
		return fmt.Errorf("index delay must be finite and nonnegative")
	}
	if o.Duration < 0 {
		return fmt.Errorf("auto-exit must be nonnegative")
	}
	if fixture != "1080" && fixture != "4k10" && fixture != "visual_sync" && fixture != "sync_pop" && fixture != "mixed" && fixture != "retimed" && fixture != "pan" && fixture != "long" && fixture != "long2398" {
		return fmt.Errorf("unknown fixture %q", fixture)
	}
	if fixtureVisual && fixture != "1080" && fixture != "mixed" && fixture != "retimed" {
		return fmt.Errorf("--fixture-visual-sync applies to the 1080, mixed and retimed fixtures")
	}
	var err error
	if o.VSync, o.VSyncSource, err = resolveVSync(vsync, vsyncRequested, configDir, os.Stderr); err != nil {
		return err
	}
	if o.ReadbackEvery < 1 {
		return fmt.Errorf("--readback-every must be at least 1")
	}
	if (o.ReadbackEvery > 1 || o.IdentityCorrespondence) && !o.Measure {
		return fmt.Errorf("--readback-every and --compare-identity require --measure")
	}
	if o.RepairStress && !o.Measure {
		return fmt.Errorf("--repair-stress requires --measure")
	}
	if minutes <= 0 || minutes > 180 {
		return fmt.Errorf("--fixture-minutes must be in (0, 180]")
	}
	if scratch != "" && !o.Measure && fixture != "sync_pop" {
		return fmt.Errorf("--scratch requires --measure or --fixture sync_pop")
	}
	// With no paths, a measurement or an explicitly named fixture generates the
	// synthetic pair; without --measure it opens an interactive window.
	if (o.Measure || fixtureRequested) && flag.NArg() == 0 && !o.Diag {
		dir, e := os.MkdirTemp("", "frankenmux-measure-")
		if e != nil {
			return e
		}
		if scratch != "" {
			os.RemoveAll(dir)
			dir = scratch
		} else {
			defer os.RemoveAll(dir)
		}
		if fixture == "sync_pop" {
			if o.Measure {
				return fmt.Errorf("--measure cannot use the sync_pop fixture: its pictures carry no numbers")
			}
			fmt.Println("generating scratch fixture", fixture)
			if e := os.MkdirAll(dir, 0o755); e != nil {
				return e
			}
			for i, rate := range testmedia.PopRates {
				p, e := testmedia.SyncPop(context.Background(), rate, 60, dir)
				if e != nil {
					return e
				}
				if i < 2 {
					o.Paths[i] = p
				} else {
					o.More = append(o.More, p)
				}
			}
			return render.Run(o)
		}
		if fixture == "long" || fixture == "long2398" {
			// Same unedited shot timeline at two rates (contiguous IDs, which differ
			// between rates, so the PTS oracle scores).
			rates := [2][2]int{{24, 1}, {25, 1}}
			if fixture == "long2398" {
				rates = [2][2]int{{24000, 1001}, {24, 1}}
			}
			fmt.Println("generating scratch fixture", fixture)
			for i, r := range rates {
				l := testmedia.LongShotList(1920, 1080, r[0], r[1], minutes*60, false)
				if o.Paths[i], _, e = testmedia.GenerateShots(context.Background(), l, testmedia.VariantA, dir); e != nil {
					return e
				}
			}
			o.CanvasWidth, o.CanvasHeight = 1920, 1080
			if o.Measure && o.Duration == 0 {
				o.Duration = 60
			}
			return render.Run(o)
		}
		s := testmedia.Spec{Width: 1920, Height: 1080, FPSNum: 24, FPSDen: 1, Frames: 1680, AudioTracks: 1}
		if fixture == "4k10" {
			s.Width = 3840
			s.Height = 2160
			s.HDR10 = true
			s.RealPQ = true
			s.Matrix = "bt2020nc"
			s.Primaries = "bt2020"
			s.Transfer = "smpte2084"
			s.Range = "tv"
		}
		if fixture == "visual_sync" || fixtureVisual {
			s.VisualSync = true
		}
		if fixture == "pan" {
			s = testmedia.Spec{Width: 1920, Height: 1080, FPSNum: 60, FPSDen: 1, Frames: 3600, Motion: true}
		}
		if fixture == "retimed" {
			s.FPSNum, s.FPSDen = 24000, 1001
		}
		o.CanvasWidth = s.Width
		o.CanvasHeight = s.Height
		fmt.Println("generating scratch fixture", fixture)
		p, e := testmedia.Generate(context.Background(), s, dir)
		if e != nil {
			return e
		}
		o.Paths = [2]string{p, p}
		switch fixture {
		case "mixed":
			// Shared timeline: B has more pictures over the same duration.
			b := s
			b.FPSNum, b.Frames = 25, s.Frames*25/24
			if o.Paths[1], e = testmedia.Generate(context.Background(), b, dir); e != nil {
				return e
			}
		case "retimed":
			// Same pictures at a faster cadence: only identity can score them.
			if o.Paths[1], e = testmedia.CadenceVariant(context.Background(), p, dir, true); e != nil {
				return e
			}
			// Identity scoring is a measurement setting; it requires --measure.
			o.IdentityCorrespondence = o.Measure
			if o.FrameAlignment == nil {
				// Both fixtures start on picture 0, as in TestComposedSync's retimed mode.
				o.FrameAlignment = &timeline.FrameAlignment{Cadences: [2]float64{24000.0 / 1001, 25}}
			}
		}
		if o.Duration == 0 && o.Measure {
			o.Duration = 60
		}
	} else if !o.Measure || len(files) == 2 {
		// With one file it is shown alone, and with none the window has the list of titles.
		if n := copy(o.Paths[:], files); n == 2 {
			o.More = files[2:]
		} else if alignmentRequested || offsetRequested {
			return fmt.Errorf("a sync on the command line needs two versions")
		}
		// A sync given on the command line is the one to use, for the pair it was given for.
		o.AutoSyncOthers = !noAutoSync && !o.Measure
		o.AutoSync = o.AutoSyncOthers && !alignmentRequested && !offsetRequested
		if !o.Measure {
			// Real files: remember their measured timing between runs. A failure
			// to open the cache only costs the re-measuring.
			var c *cache.Cache
			dir, err := cache.ResolveDir("")
			if err == nil {
				if c, err = cache.Open(context.Background(), dir, cache.Options{Warn: func(m string) { fmt.Fprintln(os.Stderr, "frankenmux: cache:", m) }}); err == nil {
					defer c.Close()
					o.Timings = render.NewCacheTimings(c)
				} else {
					fmt.Fprintln(os.Stderr, "frankenmux: timing cache off:", err)
					c = nil
				}
			}
			config, configErr := settings.ResolveDir(configDir)
			data, dataErr := store.ResolveDir("")
			if err := errors.Join(err, configErr, dataErr); err == nil {
				// Before the titles, so that it is closed after them and hears of their last change.
				var radarrErr error
				if o.Radarr, radarrErr = radarr.Open(config); radarrErr != nil {
					fmt.Fprintln(os.Stderr, "frankenmux:", radarrErr)
				}
				defer o.Radarr.Close()
				o.Titles = titles.Open(titles.WithCache(c, titles.Options{Config: config, Data: data, Cache: dir, Changed: o.Radarr.Changed, Warn: func(m string) { fmt.Fprintln(os.Stderr, "frankenmux: titles:", m) }}))
				defer o.Titles.Close()
				st := settings.NewStore(config)
				o.Settings = &st
				o.PanelFile = filepath.Join(data, "panel.json")
			} else {
				fmt.Fprintln(os.Stderr, "frankenmux: no list of titles:", err)
			}
		}
		if o.Measure && o.Duration == 0 {
			o.Duration = 60
		}
	} else {
		return fmt.Errorf("--measure takes exactly two files, or none")
	}
	return render.Run(o)
}
