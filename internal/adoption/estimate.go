package adoption

import "math"

type Basis string

const BasisEstimate Basis = "estimate"

type Estimate struct {
	Basis          Basis `json:"basis"`
	MinutesPerTurn int64 `json:"minutes_per_turn"`
	Turns          int64 `json:"turns"`
	Minutes        int64 `json:"minutes"`
	AtLeast        bool  `json:"at_least"`
}

func NewEstimate(turns int64, minutesPerTurn *int64) *Estimate {
	if minutesPerTurn == nil || *minutesPerTurn < MinMinutesPerTurn || turns < 0 {
		return nil
	}
	per := *minutesPerTurn
	e := &Estimate{Basis: BasisEstimate, MinutesPerTurn: per, Turns: turns, AtLeast: turns == math.MaxInt64}
	if turns > math.MaxInt64/per {
		e.Minutes = math.MaxInt64
		e.AtLeast = true
		return e
	}
	e.Minutes = turns * per
	return e
}

func estimateOf(shown bool, turns int64, minutesPerTurn *int64) *Estimate {
	if !shown {
		return nil
	}
	return NewEstimate(turns, minutesPerTurn)
}
