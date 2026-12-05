package inference

import (
	"fmt"
	"time"
)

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
	return (s.Latency / time.Duration(s.Requests)).Round(time.Microsecond).String()
}

func (s Stats) String() string {
	return fmt.Sprintf("Requests %d · Local %s · Cloud %s · Failed %d\nEscalation %s of auto requests · Average latency %s · Estimated cloud cost %s", s.Requests, Percent(s.Local, s.Requests), Percent(s.Cloud, s.Requests), s.Failures, Percent(s.Escalations, s.Auto), s.Average(), s.CostText())
}
