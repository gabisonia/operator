package routing

import (
	"errors"
	"testing"

	"operator/internal/evaluation"
)

func TestRouting(t *testing.T) {
	high, low := 0.7, 0.69
	for _, tc := range []struct {
		name, mode string
		score      *float64
		invalid    string
		err        error
		want       string
	}{
		{"equal threshold", "auto", &high, "", nil, "local"},
		{"below threshold", "auto", &low, "", nil, "escalate"},
		{"unavailable", "auto", nil, "", nil, "escalate"},
		{"validation overrides score", "auto", &high, "empty", nil, "escalate"},
		{"outage", "auto", nil, "", errors.New("offline"), "escalate"},
		{"local only low score", "local", &low, "", nil, "local"},
		{"local only invalid", "local", &high, "truncated", nil, "failed"},
		{"local only outage", "local", nil, "", errors.New("offline"), "failed"},
		{"cloud only", "cloud", nil, "", nil, "cloud"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := Decide(tc.mode, .7, evaluation.Report{Score: tc.score, Invalid: tc.invalid}, tc.err)
			if d.Route != tc.want || d.Reason == "" {
				t.Fatal(d)
			}
		})
	}
}

func TestReviewFailureOverridesFluentDraft(t *testing.T) {
	high := .99
	r := evaluation.Report{Score: &high, Signals: []evaluation.Signal{{Name: "self", Value: &high, NeedsReview: true, Detail: "local judge found an error or missing requirement"}}}
	if d := Decide("auto", .7, r, nil); d.Route != "escalate" || d.Reason != r.Signals[0].Detail {
		t.Fatal(d)
	}
	if d := Decide("local", .7, r, nil); d.Route != "local" {
		t.Fatal(d)
	}
}
