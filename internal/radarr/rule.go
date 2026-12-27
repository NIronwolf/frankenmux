// SPDX-License-Identifier: GPL-3.0-or-later

package radarr

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
)

// The rule is Radarr's own, as of its source at the end of 2026: UpgradableSpecification, and
// those that call it or come beside it (UpgradeDisk, UpgradeAllowed, QualityAllowedByProfile,
// CustomFormatAllowedByProfile, Repack, Proper). Left out is only that a proper for a file of
// more than a week does not come by itself, as a search still finds it.

type quality struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

type revision struct {
	Version  int  `json:"version"`
	Real     int  `json:"real"`
	IsRepack bool `json:"isRepack"`
}

func (r revision) compare(o revision) int {
	return cmp.Or(cmp.Compare(r.Real, o.Real), cmp.Compare(r.Version, o.Version))
}

type profileItem struct {
	ID      int           `json:"id"` // Of a group.
	Quality *quality      `json:"quality"`
	Items   []profileItem `json:"items"`
	Allowed bool          `json:"allowed"`
}

type profile struct {
	ID             int           `json:"id"`
	Name           string        `json:"name"`
	UpgradeAllowed bool          `json:"upgradeAllowed"`
	Cutoff         int           `json:"cutoff"` // A quality or a group.
	Items          []profileItem `json:"items"`  // The best last.
	MinScore       int           `json:"minFormatScore"`
	CutoffScore    int           `json:"cutoffFormatScore"`
	MinUpgrade     int           `json:"minUpgradeFormatScore"`
	Formats        []struct {
		Format int    `json:"format"`
		Name   string `json:"name"`
		Score  int    `json:"score"`
	} `json:"formatItems"`
}

// index is the place of a quality or group. Those of one group have the same. What is not in
// the profile is at the first place, as Radarr has it.
func (p *profile) index(id int) int {
	return max(0, slices.IndexFunc(p.Items, func(i profileItem) bool {
		return i.Quality != nil && i.Quality.ID == id || i.ID > 0 && i.ID == id ||
			slices.ContainsFunc(i.Items, func(g profileItem) bool { return g.Quality != nil && g.Quality.ID == id })
	}))
}

// firstAllowed is the place of the lowest quality that is wanted.
func (p *profile) firstAllowed() int {
	return max(0, slices.IndexFunc(p.Items, func(i profileItem) bool { return i.Allowed }))
}

// release is what Radarr reads in a name.
type release struct {
	quality  quality
	revision revision
	group    string
	score    int
}

// The setting for propers and repacks.
const (
	propersPrefer      = "preferAndUpgrade"
	propersDoNot       = "doNotUpgrade"
	propersDoNotPrefer = "doNotPrefer"
)

// replaces reports whether Radarr would put offer in the place of have, and why or why not. The
// reason goes on after "because".
func (p *profile) replaces(have, offer release, propers string) (bool, string) {
	if len(p.Items) == 0 {
		return false, "the profile has no qualities"
	}
	at := p.index(offer.quality.ID)
	better := cmp.Compare(at, p.index(have.quality.ID))
	newer := offer.revision.compare(have.revision)
	sameNewer := have.quality.ID == offer.quality.ID && newer > 0
	cutoff := p.index(p.Cutoff)
	if !p.UpgradeAllowed {
		cutoff = p.firstAllowed()
	}
	belowCutoff := p.index(have.quality.ID) < cutoff || sameNewer
	scoreCutoff := p.CutoffScore
	if !p.UpgradeAllowed {
		scoreCutoff = p.MinScore
	}
	switch {
	case !p.Items[at].Allowed:
		return false, fmt.Sprintf("the profile does not want %s", offer.quality.Name)
	case offer.score < p.MinScore:
		return false, fmt.Sprintf("its score of %d is below the least that the profile takes, %d", offer.score, p.MinScore)
	case better < 0:
		return false, fmt.Sprintf("%s ranks below %s", offer.quality.Name, have.quality.Name)
	case !p.UpgradeAllowed && (better > 0 || better == 0 && newer > 0 || offer.score > have.score) && !sameNewer:
		return false, "the profile has upgrades turned off"
	case !belowCutoff && have.score >= scoreCutoff:
		return false, "this file is as good as the profile asks for"
	case sameNewer && propers == propersDoNot:
		return false, "Radarr is set not to fetch propers and repacks"
	case sameNewer && offer.revision.IsRepack && propers != propersDoNotPrefer && (have.group == "" || !strings.EqualFold(have.group, offer.group)):
		return false, "it is a repack of another group"
	case better > 0 && belowCutoff:
		return true, fmt.Sprintf("%s ranks above %s", offer.quality.Name, have.quality.Name)
	case propers != propersDoNotPrefer && newer > 0:
		return true, "it is a proper or repack"
	case !p.UpgradeAllowed:
		return false, "the profile has upgrades turned off"
	case propers != propersDoNotPrefer && newer < 0:
		return false, "this file is a proper or repack"
	case better > 0:
		return false, "this file has the quality that the profile stops at"
	case offer.score <= have.score:
		return false, fmt.Sprintf("its score of %d is not above %d", offer.score, have.score)
	case have.score >= p.CutoffScore:
		return false, "this file has the score that the profile stops at"
	case offer.score < have.score+p.MinUpgrade:
		return false, fmt.Sprintf("its score is higher by less than the %d that the profile asks for", p.MinUpgrade)
	}
	return true, fmt.Sprintf("its score of %d is above %d", offer.score, have.score)
}
