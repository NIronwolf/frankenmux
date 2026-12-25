// SPDX-License-Identifier: GPL-3.0-or-later

package autoalign

import "fmt"

// Every number the detector, matcher and gates use is named here. They are the
// design note's STARTING VALUES (docs/design/auto-alignment.md, owner decision
// 4): they are tuned on fixtures and reviewed by the owner before the feature is
// enabled by default. None of them is a claim about real releases. The residual
// envelope (one picture for a timestamp offset, half a picture for an ordinal
// cadence) and the five-pair excursion run live in internal/sync
// (FrameAlignment.CheckMatches) and are applied from there.

// DetectorVersion changes whenever detection or matching changes in a way that
// changes results. It is part of the null-test seed.
const DetectorVersion = "1"

// Bounds on what is accepted at all, not tuning values. Outside them a file is
// refused: no arithmetic here has to cope with it.
const (
	minRate, maxRate = 1.0, 1000.0 // Pictures per second.
	// maxBins bounds one offset histogram (about 50 MB), which grows with the
	// time the events span on both sides: 48 hours in all at 24 pictures per
	// second. manyBins is where fewer searches run side by side.
	maxBins  = 1 << 22
	manyBins = 1 << 19
)

// DetectParams are the event detector's values (design note section 4). Levels
// are 8-bit display code values.
type DetectParams struct {
	CandidateFloor   float64 // T_min: smallest mean absolute block change that can be an edge.
	CandidateFactor  float64 // Robust deviations above the local median an edge needs.
	RelaxedFloor     float64 // T_min of the one relaxed re-run.
	RelaxedFactor    float64 // Factor of the relaxed re-run.
	RelaxBelow       int     // Re-run relaxed when a side has fewer hard events.
	MADScale         float64 // Makes a median absolute deviation comparable to a sigma.
	MADFloor         float64 // Smallest MAD used, so quantized codes cannot give a zero-width bar. Not in the note.
	MedianSeconds    float64 // Half width of the window for median and MAD.
	FlashShare       float64 // |D| must be at least this share of M to be a flash edge.
	PlateauPictures  int     // Longest plateau flash.
	PlateauHold      float64 // Share of the rise a plateau stays away from the base.
	ReturnShare      float64 // Share of the rise within which the level has returned.
	DecayPictures    int     // Longest decaying flash.
	DecayRise        float64 // Largest share of the rise a decay may grow by per picture.
	ClusterGap       int     // Candidates this many pictures apart are one cut.
	BlendShare       float64 // The picture before a cluster joins it from this share of the peak.
	ClusterPictures  int     // A longer cluster is sustained motion, not a cut. Not in the note.
	RampPictures     int     // Shortest gradual event.
	RampFloor        float64 // Smallest noise bound for a gradual picture.
	RampMADFactor    float64 // Noise bound in MADs.
	RampCosine       float64 // Direction agreement between successive changes.
	RampConsistent   float64 // Share of the run that must agree.
	RampChange       float64 // Smallest cumulative block change of a gradual event.
	FlickerPerSecond float64 // Hard-event density that is strobing...
	FlickerSeconds   float64 // ...when it lasts this long.
	RegularEvents    int     // This many consecutive hard events...
	RegularCV        float64 // ...with a gap CV below this are a montage or metronome.
	LostBreakSeconds float64 // A longer lost stretch ends a run of successive events, as a hole does.
	// A strobe that changes most pictures raises the median its changes are judged
	// against, so no event is found. A change is therefore also a break when it
	// goes back to a picture shown just before (from CandidateFloor up), or when
	// it is at least StrobeChange and does not carry on in the direction of the
	// previous such change, as motion does. StrobeShare of the changes in a
	// FlickerSeconds window being breaks is strobing; 0.4 takes in two-picture
	// holds (a share of one half). Not in the note.
	StrobeChange float64
	StrobeShare  float64
	// Where the bar a change must clear to be an edge stands above this share of
	// the file's typical cut (the median strength of its cuts), a cut would not
	// have been recognised, and the time is busy: labelled, never refused. Not in
	// the note.
	BusyShare float64
}

// MatchParams are the matcher's values (sections 6 and 7).
type MatchParams struct {
	Peaks         int     // Offset peaks kept per ratio.
	PeakPairs     int     // Fewest hard pairs a global peak needs.
	SwitchPenalty float64 // Cost of changing hypothesis inside the chain.
	GradualWeight float64 // Weight of a gradual pair; a hard pair weighs 1.
	MaxGapSeconds float64 // Q_max: a longer scanned gap splits a piece.
	QuietSeconds  float64 // A gap longer than this and...
	QuietFactor   float64 // ...this many median event gaps is labelled quiet.
	// Two neighbouring matches are not bridged when the events between them
	// contradict the alignment, that is events the other side shows nothing for:
	// ContraryAgree neighbouring ones of each side that agree on another offset,
	// ContraryBoth on each side, or ContraryOne on one side alone. Detectors miss
	// some events on either side, so a few unrelated strays do not split. Not in
	// the note.
	ContraryAgree int
	ContraryBoth  int
	ContraryOne   int
	NullTrials    int // Shuffled-gap trials of gate G7.
}

// Gates are the values of gates G1 to G9 (section 7). G10 is the validation of
// internal/sync and has no value of its own.
type Gates struct {
	MinEvents   int     // G1: hard events per side in the piece.
	MinMatches  int     // G2: matched hard events.
	MinInliers  float64 // G3: matched share of the smaller event count.
	MaxRMS      float64 // G4: RMS residual, in pictures.
	MaxResidual float64 // G4: largest residual, in pictures.
	MinSpan     float64 // G5: seconds of A the matches span.
	MinGapCV    float64 // G5: coefficient of variation of the matched gaps.
	MinGaps     int     // G5: fewest gaps free of unmeasured time to judge that by. Not in the note.
	MaxRunnerUp float64 // G6: best competitor as a share of the piece's score.
	MinOverNull float64 // G7: piece score over the best null score.
	MaxLost     float64 // G8: lost share of the overlap's pictures.
	MaxFlicker  float64 // G8: flicker share of scanned time.
}

// Params holds every tunable value.
type Params struct {
	Detect DetectParams
	Match  MatchParams
	Gates  Gates
}

// DefaultParams returns the design note's starting values.
func DefaultParams() Params {
	return Params{
		Detect: DetectParams{
			CandidateFloor: 6, CandidateFactor: 8, RelaxedFloor: 4, RelaxedFactor: 5, RelaxBelow: 12,
			MADScale: 1.4826, MADFloor: 0.25, MedianSeconds: 5,
			FlashShare: 0.5, PlateauPictures: 6, PlateauHold: 0.5, ReturnShare: 0.25, DecayPictures: 24, DecayRise: 0.1,
			ClusterGap: 2, BlendShare: 0.25, ClusterPictures: 8,
			RampPictures: 8, RampFloor: 0.3, RampMADFactor: 3, RampCosine: 0.5, RampConsistent: 0.8, RampChange: 20,
			FlickerPerSecond: 4, FlickerSeconds: 2, RegularEvents: 8, RegularCV: 0.2, LostBreakSeconds: 1,
			StrobeChange: 20, StrobeShare: 0.4, BusyShare: 0.5,
		},
		Match: MatchParams{
			Peaks: 16, PeakPairs: 6, SwitchPenalty: 2, GradualWeight: 0.5,
			MaxGapSeconds: 120, QuietSeconds: 30, QuietFactor: 6,
			ContraryAgree: 2, ContraryBoth: 4, ContraryOne: 5, NullTrials: 500,
		},
		Gates: Gates{
			MinEvents: 8, MinMatches: 8, MinInliers: 0.6, MaxRMS: 0.4, MaxResidual: 1,
			MinSpan: 60, MinGapCV: 0.35, MinGaps: 5, MaxRunnerUp: 0.5, MinOverNull: 2,
			MaxLost: 0.02, MaxFlicker: 0.3,
		},
	}
}

// validate rejects values that would disable a gate or a bound by accident.
func (p Params) validate() error {
	d, m, g := p.Detect, p.Match, p.Gates
	for name, v := range map[string]float64{
		"CandidateFloor": d.CandidateFloor, "CandidateFactor": d.CandidateFactor, "RelaxedFloor": d.RelaxedFloor,
		"RelaxedFactor": d.RelaxedFactor, "MADScale": d.MADScale, "MADFloor": d.MADFloor, "MedianSeconds": d.MedianSeconds,
		"FlashShare": d.FlashShare, "PlateauPictures": float64(d.PlateauPictures), "PlateauHold": d.PlateauHold,
		"ReturnShare": d.ReturnShare, "DecayPictures": float64(d.DecayPictures), "DecayRise": d.DecayRise,
		"ClusterGap": float64(d.ClusterGap), "BlendShare": d.BlendShare, "ClusterPictures": float64(d.ClusterPictures),
		"RampPictures": float64(d.RampPictures), "RampFloor": d.RampFloor, "RampMADFactor": d.RampMADFactor,
		"RampCosine": d.RampCosine, "RampConsistent": d.RampConsistent, "RampChange": d.RampChange,
		"FlickerPerSecond": d.FlickerPerSecond, "FlickerSeconds": d.FlickerSeconds,
		"RegularEvents": float64(d.RegularEvents), "RegularCV": d.RegularCV, "LostBreakSeconds": d.LostBreakSeconds, "StrobeChange": d.StrobeChange, "StrobeShare": d.StrobeShare, "BusyShare": d.BusyShare,
		"Peaks": float64(m.Peaks), "PeakPairs": float64(m.PeakPairs), "SwitchPenalty": m.SwitchPenalty,
		"GradualWeight": m.GradualWeight, "MaxGapSeconds": m.MaxGapSeconds, "QuietSeconds": m.QuietSeconds,
		"QuietFactor": m.QuietFactor, "ContraryAgree": float64(m.ContraryAgree), "ContraryBoth": float64(m.ContraryBoth), "ContraryOne": float64(m.ContraryOne), "NullTrials": float64(m.NullTrials),
		"MinEvents": float64(g.MinEvents), "MinMatches": float64(g.MinMatches), "MinInliers": g.MinInliers,
		"MaxRMS": g.MaxRMS, "MaxResidual": g.MaxResidual, "MinSpan": g.MinSpan, "MinGapCV": g.MinGapCV, "MinGaps": float64(g.MinGaps),
		"MaxRunnerUp": g.MaxRunnerUp, "MinOverNull": g.MinOverNull, "MaxLost": g.MaxLost, "MaxFlicker": g.MaxFlicker,
	} {
		if !(v > 0) {
			return fmt.Errorf("parameter %s must be positive, got %g", name, v)
		}
	}
	return nil
}
