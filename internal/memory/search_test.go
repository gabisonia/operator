package memory

import (
	"context"
	"strings"
	"testing"

	"operator/internal/chat"
)

type readFunc func(context.Context, string, int64, string) ([]Match, error)

func (f readFunc) SearchTurns(ctx context.Context, name string, v int64, q string) ([]Match, error) {
	return f(ctx, name, v, q)
}

func TestEnrichValidatesScopeAndPromptBudget(t *testing.T) {
	var calls int
	fn := New(readFunc(func(_ context.Context, name string, v int64, q string) ([]Match, error) {
		calls++
		if name != "trip" || v != 8 || q != "delivery" {
			t.Fatal(name, v, q)
		}
		return []Match{{ID: 7, User: "delivery", Assistant: "June 17"}}, nil
	}), "trip", 8)
	prompt := []chat.Message{{Role: "user", Content: strings.Repeat("X", 1200)}, {Role: "assistant", Content: "OK"}, {Role: "user", Content: "Pinned user note: important. What date?"}}
	for _, args := range []string{`{}`, `{"query":""}`, `{"query":"a b c d e f g"}`} {
		if _, _, err := Enrich(t.Context(), fn, args, prompt, 400); err == nil {
			t.Fatal(args)
		}
	}
	if calls != 0 {
		t.Fatal("invalid arguments reached database")
	}
	msgs, ids, err := Enrich(t.Context(), fn, `{"query":"delivery"}`, prompt, 400)
	if err != nil || len(ids) != 1 || ids[0] != 7 || len(msgs) != 1 || len(msgs[0].Content) > 400 || !strings.HasSuffix(msgs[0].Content, prompt[2].Content) || !strings.Contains(msgs[0].Content, "June 17") {
		t.Fatal(msgs, ids, err)
	}
	if _, _, err := Enrich(t.Context(), fn, `{"query":"delivery"}`, prompt, len(prompt[2].Content)); err == nil {
		t.Fatal("accepted oversized evidence")
	}
}
