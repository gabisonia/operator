package inference

import (
	"context"
	"errors"
	"strings"
	"testing"

	"operator/config"
	"operator/internal/chat"
	"operator/internal/evaluation"
	"operator/internal/memory"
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

type searchFunc func(context.Context, string, int64, string) ([]memory.Match, error)

func (f searchFunc) SearchTurns(ctx context.Context, name string, version int64, q string) ([]memory.Match, error) {
	return f(ctx, name, version, q)
}

func TestBeforeInvokeOnceAcrossRouting(t *testing.T) {
	cfg, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Memory.Timing = "before_invoke"
	for _, tc := range []struct {
		mode         string
		fail, cancel bool
		wantCalls    int
	}{
		{"auto", false, false, 2}, {"cloud", false, false, 1}, {"local", true, false, 1}, {"auto", false, true, 0},
	} {
		ctx, cancel := context.WithCancel(t.Context())
		searches, calls := 0, 0
		query := memory.SessionQuery{Name: "test", Version: 2, Question: "current question", Reader: searchFunc(func(context.Context, string, int64, string) ([]memory.Match, error) {
			searches++
			if tc.cancel {
				cancel()
				return nil, context.Canceled
			}
			if tc.fail {
				return nil, errors.New("offline")
			}
			return []memory.Match{{ID: 2, User: "saved source"}}, nil
		})}
		model := generate(func(_ context.Context, msgs []chat.Message) (chat.Answer, error) {
			calls++
			if strings.Contains(msgs[len(msgs)-1].Content, "saved source") == tc.fail {
				t.Fatal(msgs)
			}
			if tc.mode == "auto" && calls == 1 {
				return chat.Answer{Text: "cut", Finish: "length"}, nil
			}
			return chat.Answer{Text: "answer"}, nil
		})
		engine := Engine{Local: model, Cloud: model, Config: cfg, Evaluator: evaluation.New([]config.Strategy{{Name: "validation", Weight: 1}}, nil)}
		res := engine.RunSession(ctx, []chat.Message{{Role: "user", Content: query.Question}}, tc.mode, .7, &query)
		cancel()
		use := res.Record.Tool
		if searches != 1 || calls != tc.wantCalls || use == nil || use.Timing != "before_invoke" || use.Request != nil || (use.Status == "failed") != (tc.fail || tc.cancel) || (res.Answer == "") != tc.cancel {
			t.Fatal(tc, searches, calls, res)
		}
	}
}
