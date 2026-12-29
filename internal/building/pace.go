// SPDX-License-Identifier: GPL-3.0-or-later

package building

import (
	"math"
	"time"
)

// pace turns how far each step of a build is into how far all of it is, and into how long it still
// takes. The time goes by nothing but the build's own speed so far.
type pace struct {
	costs [3]float64 // Of Building, Checking and Placing, against each other.

	at    State
	since time.Time
	each  float64 // The seconds for a cost of one, by the steps before.
	done  float64
	left  time.Duration
}

// Building reads the versions and writes the file, and Checking reads all of that again:
// that took much less time on one computer and three times as long on another. Placing
// takes time only if the folder is on another disk: the file is copied there and compared.
func newPace(otherDisk bool) *pace {
	p := &pace{costs: [3]float64{1, 1, 0}}
	if otherDisk {
		p.costs[2] = 1
	}
	return p
}

// Until so much of a step is done its speed says nothing.
const (
	paceTime = 3 * time.Second
	pacePart = .03
)

// step takes in that the step s is part done. It returns how much of all is done, which never goes
// back, and about how long the rest takes, 0 while that is not known.
func (p *pace) step(s State, part float64, now time.Time) (done float64, left time.Duration) {
	if s < Building || s > Placing {
		return p.done, p.left
	}
	part = min(1, max(0, part))
	if s != p.at {
		if cost := p.cost(p.at); cost > 0 && now.Sub(p.since) >= paceTime {
			p.each = now.Sub(p.since).Seconds() / cost
		}
		p.at, p.since = s, now
	}
	before, all := 0., 0.
	for i, c := range p.costs {
		all += c
		if State(i)+Building < s {
			before += c
		}
	}
	cost := p.cost(s)
	p.done = max(p.done, (before+cost*part)/all)
	each := p.each
	if took := now.Sub(p.since); took >= paceTime && part >= pacePart && cost > 0 {
		each = took.Seconds() / (part * cost)
	}
	if each > 0 {
		p.left = plainTime(each*(all-before-cost*part), p.left)
	}
	return p.done, p.left
}

func (p *pace) cost(s State) float64 {
	if s < Building || s > Placing {
		return 0
	}
	return p.costs[s-Building]
}

// plainTime is a time as people say it: in steps of 5 seconds, or in minutes. It stays as it was
// where it would only go back and forth between two of those.
func plainTime(seconds float64, was time.Duration) time.Duration {
	step := 5.
	if seconds > 90 {
		step = 60
	}
	now := time.Duration(max(1, math.Ceil(seconds/step))*step) * time.Second
	if was > 0 && now > was && now-was <= time.Duration(step)*time.Second && seconds < was.Seconds()+step/2 {
		return was
	}
	return now
}
