package inference

import (
	"fmt"
	"time"
)

// AnswerSource describes the call that supplied the answer shown to the user.
func (r Record) AnswerSource() string {
	switch {
	case r.Selected == "local" && r.Local != nil:
		return "Local · " + r.Local.Provider + " / " + r.Local.Model
	case r.Selected == "cloud" && r.Cloud != nil:
		return "Cloud · " + r.Cloud.Provider + " / " + r.Cloud.Model
	default:
		return "No answer"
	}
}

func Elapsed(d time.Duration) string {
	if d > 0 && d < time.Millisecond {
		return "<1ms"
	}
	return d.Round(time.Millisecond).String()
}

type Stats struct {
	Requests, Local, Cloud, Auto, Escalations, Failures, UnknownCosts int
	Latency                                                           time.Duration
	KnownCost                                                         float64
}

func (s *Stats) Add(r Record) {
	s.Requests++
	s.Latency += r.Total
	switch r.Selected {
	case "local":
		s.Local++
	case "cloud":
		s.Cloud++
	}
	if r.Mode == "auto" {
		s.Auto++
	}
	if r.Route == "escalate" {
		s.Escalations++
	}
	if r.Error != "" {
		s.Failures++
	}
	if r.Cost != nil {
		s.KnownCost += *r.Cost
	} else if r.Cloud != nil {
		s.UnknownCosts++
	}
}

func Percent(n, d int) string {
	if d == 0 {
		return "n/a"
	}
	return fmt.Sprintf("%.1f%%", 100*float64(n)/float64(d))
}

func (s Stats) CostText() string {
	if s.UnknownCosts > 0 {
		return fmt.Sprintf("$%.6f known, %d cloud call(s) unpriced", s.KnownCost, s.UnknownCosts)
	}
	return fmt.Sprintf("$%.6f", s.KnownCost)
}

func (s Stats) Average() string {
	if s.Requests == 0 {
		return "n/a"
	}
	return Elapsed(s.Latency / time.Duration(s.Requests))
}

func (s Stats) String() string {
	return fmt.Sprintf("Requests %d · Local %s · Cloud %s · Failed %d\nEscalation %s of auto requests · Average latency %s · Estimated cloud cost %s", s.Requests, Percent(s.Local, s.Requests), Percent(s.Cloud, s.Requests), s.Failures, Percent(s.Escalations, s.Auto), s.Average(), s.CostText())
}
