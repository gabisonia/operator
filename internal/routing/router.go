// Package routing implements the routing policy independently of provider I/O.
package routing

import "operator/internal/evaluation"

type Decision struct {
	Route  string
	Reason string
}

func Decide(mode string, threshold float64, r evaluation.Report, localErr error) Decision {
	if mode == "cloud" {
		return Decision{"cloud", "cloud-only mode"}
	}
	reason := escalationReason(threshold, r, localErr)
	if mode == "local" {
		if localErr != nil || r.Invalid != "" {
			return Decision{"failed", reason}
		}
		if reason != "" {
			return Decision{"local", "local-only mode: " + reason}
		}
		return Decision{"local", "local-only mode"}
	}
	if reason != "" {
		return Decision{"escalate", reason}
	}
	return Decision{"local", "score met threshold"}
}

func escalationReason(threshold float64, r evaluation.Report, localErr error) string {
	if localErr != nil {
		return "local inference failed: " + localErr.Error()
	}
	if r.Invalid != "" {
		return r.Invalid
	}
	for _, s := range r.Signals {
		if s.NeedsReview {
			return s.Detail
		}
	}
	if r.Score == nil {
		return "no weighted evaluation signal available"
	}
	if *r.Score < threshold {
		return "score below threshold"
	}
	return ""
}
