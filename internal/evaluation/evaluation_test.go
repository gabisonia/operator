package evaluation

import (
	"context"
	"math"
	"testing"

	"operator/config"
	"operator/internal/chat"
)

func num(v float64) *float64 { return &v }

func TestComposite(t *testing.T) {
	signals := []Signal{{Value: num(0.2), Weight: 1}, {Value: nil, Weight: 100}, {Value: num(1), Weight: 3}, {Value: num(0.7), Weight: 0}}
	if got := Composite(signals); got == nil || math.Abs(*got-.8) > 1e-12 {
		t.Fatal(got)
	}
	if Composite([]Signal{{Weight: 1}}) != nil {
		t.Fatal("invented a score")
	}
}

func TestTokenSignals(t *testing.T) {
	a := chat.Answer{Tokens: []chat.Token{{Logprob: num(math.Log(.25)), Top: []chat.Alternative{{Logprob: num(math.Log(.25))}, {Logprob: num(math.Log(.5))}}}}}
	p := logprob(t.Context(), nil, a)
	h := entropy(t.Context(), nil, a)
	if p.Value == nil || *p.Value != .25 {
		t.Fatal(p)
	}
	want := 1 - (1.5*math.Log(2))/math.Log(3)
	if h.Value == nil || math.Abs(*h.Value-want) > 1e-12 {
		t.Fatal(h)
	}
	for _, input := range []chat.Answer{{}, {Tokens: []chat.Token{{}}}, {Tokens: []chat.Token{{Logprob: num(.4), Top: []chat.Alternative{{Logprob: nil}}}}}} {
		if logprob(t.Context(), nil, input).Value != nil || entropy(t.Context(), nil, input).Value != nil {
			t.Fatal("invalid token data accepted")
		}
	}
}

type judge string

func (j judge) Generate(context.Context, []chat.Message) (chat.Answer, error) {
	return chat.Answer{Text: string(j)}, nil
}

func TestJudgeAndValidation(t *testing.T) {
	for _, tc := range []struct {
		reply     string
		available bool
	}{{`{"check":"8 times 7 equals 56.","grounded":true,"verdict":"supported","score":0.5}`, true}, {`{"score":0.5}`, false}, {`{}`, false}, {`{"score":1.4}`, false}, {"maybe", false}} {
		s := self(judge(tc.reply))(t.Context(), nil, chat.Answer{Text: "56"})
		if (s.Value != nil) != tc.available || s.NeedsReview == tc.available {
			t.Fatal(tc, s)
		}
	}
	p := New([]config.Strategy{{Name: "self", Weight: 1}, {Name: "validation"}}, nil)
	for _, a := range []chat.Answer{{Text: " "}, {Text: "cut off", Finish: "length"}} {
		r := p.Evaluate(t.Context(), nil, a)
		if r.Invalid == "" || len(r.Signals) != 1 {
			t.Fatal(r)
		}
	}
}

func TestReferencedSteps(t *testing.T) {
	const steps = "**Step 1: First weigh**\nGo to Step 2.\n**Step 2: Second weigh**\nRepeat Step 1.\n"
	for _, tc := range []struct{ text, missing string }{
		{steps + "**Step 3: Third weigh**\nPlace the coin from Step 4 on the balance scale.", "4"},
		{steps, ""},
		{steps + "\n```text\ngo to step 4\n```", ""},
		{"Please repeat step 4 of the installation guide.", ""},
	} {
		if got := missingStep(tc.text); got != tc.missing {
			t.Errorf("missingStep = %q, want %q", got, tc.missing)
		}
	}
	p := New([]config.Strategy{{Name: "validation"}, {Name: "self", Weight: 1}}, nil)
	r := p.Evaluate(t.Context(), nil, chat.Answer{Text: steps + "Return to Step 4."})
	if len(r.Signals) != 1 || !r.Signals[0].NeedsReview {
		t.Fatal(r)
	}
}

func TestGroundingBeforeAcceptingSupportedVerdict(t *testing.T) {
	for _, fields := range []string{`"grounded":false,`, ""} {
		j := judge(`{"check":"The claimed results were never observed.",` + fields + `"verdict":"supported","score":0.99}`)
		if !self(j)(t.Context(), nil, chat.Answer{Text: "draft"}).NeedsReview {
			t.Fatal("accepted unsubstantiated verdict", fields)
		}
	}
}

func TestReviewVerdicts(t *testing.T) {
	for _, verdict := range []string{"incorrect", "uncertain", "unsupported-value"} {
		j := judge(`{"check":"An outcome remains unresolved.","grounded":true,"verdict":"` + verdict + `","score":0.99}`)
		if !self(j)(t.Context(), nil, chat.Answer{Text: "draft"}).NeedsReview {
			t.Fatal(verdict)
		}
	}
}
