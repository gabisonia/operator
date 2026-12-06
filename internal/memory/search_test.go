package memory

import (
	"context"
	"slices"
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

func TestBeforeInvokeUsesOriginalQuestionAndBoundsEvidence(t *testing.T) {
	const question = "Which parcel did we decide to send back to the store yesterday?"
	msgs := []chat.Message{{Role: "user", Content: "old question"}, {Role: "assistant", Content: "old answer"}, {Role: "user", Content: "Pinned note and summary\n" + question}}
	var calls int
	q := SessionQuery{Reader: readFunc(func(_ context.Context, name string, version int64, input string) ([]Match, error) {
		calls++
		if name != "trip" || version != 7 || input != question {
			t.Fatal(name, version, input)
		}
		return []Match{{ID: 7, User: "Parcel 42", Assistant: "Return it."}, {ID: 8, User: strings.Repeat("x", 500)}}, nil
	}), Name: "trip", Version: 7, Question: question}
	got, ids, err := q.BeforeInvoke(t.Context(), msgs, 300)
	if err != nil || calls != 1 || len(ids) != 1 || ids[0] != 7 || !strings.Contains(got[len(got)-1].Content, "Parcel 42") || !strings.HasSuffix(got[len(got)-1].Content, msgs[2].Content) {
		t.Fatal(got, ids, err)
	}
	if _, _, err := q.BeforeInvoke(t.Context(), msgs, len(msgs[2].Content)); err == nil {
		t.Fatal("evidence cannot displace current request")
	}
	q.Reader = readFunc(func(context.Context, string, int64, string) ([]Match, error) { return nil, nil })
	got, ids, err = q.BeforeInvoke(t.Context(), msgs, 300)
	if err != nil || len(ids) != 0 || !slices.Equal(msgs, got) {
		t.Fatal(got, ids, err)
	}
}
