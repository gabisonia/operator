package inference

import (
	"context"
	"errors"
	"testing"

	"operator/config"
	"operator/internal/chat"
	"operator/internal/evaluation"
)

type generate func(context.Context, []chat.Message) (chat.Answer, error)

func (g generate) Generate(ctx context.Context, m []chat.Message) (chat.Answer, error) {
	return g(ctx, m)
}

func TestLocalFailureAndCancellation(t *testing.T) {
	c, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}
	for _, cancelLocal := range []bool{false, true} {
		ctx, cancel := context.WithCancel(t.Context())
		cloudCalls := 0
		e := Engine{Config: c, Evaluator: evaluation.New(c.Strategies, nil)}
		e.Local = generate(func(context.Context, []chat.Message) (chat.Answer, error) {
			if cancelLocal {
				cancel()
				return chat.Answer{}, context.Canceled
			}
			return chat.Answer{}, errors.New("Ollama offline")
		})
		e.Cloud = generate(func(context.Context, []chat.Message) (chat.Answer, error) {
			cloudCalls++
			in, out := int64(100), int64(10)
			return chat.Answer{Text: "fallback", Usage: chat.Usage{Input: &in, Output: &out}}, nil
		})
		result := e.Run(ctx, []chat.Message{{Role: "user", Content: "question"}}, "auto", .7)
		cancel()
		r := result.Record
		if r.Evaluation != nil || r.Local == nil || r.Total <= 0 {
			t.Fatal(r)
		}
		if cancelLocal {
			if r.Error == "" || cloudCalls != 0 || r.Route != "failed" || result.Answer != "" {
				t.Fatal(r)
			}
		} else {
			if r.Error != "" || cloudCalls != 1 || r.Route != "escalate" || result.Answer != "fallback" || r.Cost == nil || *r.Cost != .00012 {
				t.Fatal(r)
			}
		}
	}
}
