package benchmark

import (
	"context"
	"errors"
	"strings"
	"testing"

	"operator/config"
	"operator/internal/chat"
	"operator/internal/evaluation"
	"operator/internal/inference"
)

type stub struct{}

func (stub) Generate(_ context.Context, m []chat.Message) (chat.Answer, error) {
	if m[0].Content == "good" {
		return chat.Answer{Text: "ok"}, nil
	}
	return chat.Answer{}, nil
}

func TestBenchmarkLabels(t *testing.T) {
	for _, s := range []string{"", "null", "{}", "{bad", "{\"prompt\":\"q\"}"} {
		if _, err := Read(strings.NewReader(s)); err == nil {
			t.Fatal(s)
		}
	}
	yes, no := true, false
	c, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}
	e := inference.Engine{Local: stub{}, Cloud: stub{}, Evaluator: evaluation.New([]config.Strategy{{Name: "validation", Weight: 1}}, nil), Config: c}
	var output strings.Builder
	b, err := Run(t.Context(), &e, []Row{{"good", &no}, {"good", &no}, {"good", &yes}, {"bad", &yes}, {"bad", &no}}, &output)
	if err != nil || b.TP != 1 || b.FP != 1 || b.TN != 2 || b.FN != 1 || b.Stats.Failures != 2 || b.Stats.UnknownCosts != 2 {
		t.Fatal(b, err)
	}
	for _, want := range []string{"[1/5]", "Expected escalate · Routed local", "Answer: Local · ollama /", "[5/5]", "Answer: No answer", "Error:", "Total:"} {
		if !strings.Contains(output.String(), want) {
			t.Errorf("missing %q in %s", want, &output)
		}
	}
	for _, s := range []string{"precision 50.0%", "Recall 50.0%", "acceptance 60.0%", "2 cloud call(s) unpriced"} {
		if !strings.Contains(b.String(), s) {
			t.Fatal(b)
		}
	}
}

type cancelAfterRow struct{ cancel context.CancelFunc }

func (w cancelAfterRow) Write(p []byte) (int, error) {
	w.cancel()
	return len(p), nil
}

func TestCheckpointedBenchmarkResumesFromLastCompletedRow(t *testing.T) {
	c, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}
	e := &inference.Engine{Local: stub{}, Cloud: stub{}, Evaluator: evaluation.New([]config.Strategy{{Name: "validation", Weight: 1}}, nil), Config: c}
	no := false
	rows := []Row{{"good", &no}, {"good", &no}}
	dir := t.TempDir()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	partial, err := RunCheckpointed(ctx, e, rows, cancelAfterRow{cancel}, dir)
	if !errors.Is(err, context.Canceled) || partial.Stats.Requests != 1 {
		t.Fatal(partial, err)
	}
	var out strings.Builder
	resumed, err := RunCheckpointed(t.Context(), e, rows, &out, dir)
	if err != nil || resumed.TN != 2 || !strings.Contains(out.String(), "[2/2]") || strings.Contains(out.String(), "[1/2]") {
		t.Fatal(resumed, err, out.String())
	}
	out.Reset()
	done, err := RunCheckpointed(t.Context(), e, rows, &out, dir)
	if err != nil || done != resumed || !strings.Contains(out.String(), "Restored 2/2") {
		t.Fatal(done, err, out.String())
	}
	out.Reset()
	rows[0].Prompt = "changed"
	_, err = RunCheckpointed(t.Context(), e, rows, &out, dir)
	if err != nil || !strings.Contains(out.String(), "[1/2]") {
		t.Fatal(err, out.String())
	}
}
