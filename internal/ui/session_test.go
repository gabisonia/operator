package ui

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"operator/config"
	"operator/internal/chat"
	"operator/internal/evaluation"
	"operator/internal/inference"
	"operator/internal/persistence"
)

type responder func(context.Context, []chat.Message) (chat.Answer, error)

func (f responder) Generate(ctx context.Context, m []chat.Message) (chat.Answer, error) {
	return f(ctx, m)
}

func TestResponseLayout(t *testing.T) {
	score := 0.4
	tokens := int64(12)
	r := inference.Record{
		Mode: "auto", Route: "escalate", Reason: "score below threshold", Threshold: 0.7,
		Selected: "cloud", Total: 4 * time.Second,
		Local:      &inference.Call{Provider: "ollama", Model: "local-model", Duration: time.Second},
		Evaluation: &evaluation.Report{Score: &score}, EvaluationTime: time.Second,
		Cloud: &inference.Call{Provider: "openai-compatible", Model: "cloud-model", Duration: 2 * time.Second, Usage: chat.Usage{Output: &tokens}},
	}
	got := format(inference.Result{Answer: "answer text", Record: r}, false)
	for _, want := range []string{"Cloud · openai-compatible / cloud-model", "Total response time  4s", "answer text", "Routing", "score below threshold", "0.400 / threshold 0.7", "Execution", "Local inference 1s", "Evaluation      1s", "Cloud inference 2s", "12 output tokens", "6.0 tok/s end-to-end", "Est. cloud cost unavailable"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	if strings.Index(got, "cloud-model") > strings.Index(got, "answer text") || strings.Contains(got, "input tokens") {
		t.Fatal(got)
	}
	r.Selected, r.Route, r.Error = "", "failed", "canceled"
	r.Cloud, r.Evaluation = nil, nil
	got = format(inference.Result{Record: r}, false)
	if !strings.Contains(got, "No answer") || strings.Contains(got, "Cloud inference") || strings.Contains(got, "Local score") {
		t.Fatal(got)
	}
}

// Drive the same asynchronous actions as a submitted Bubble Tea input.
func submit(t *testing.T, m *Model, line string) finished {
	t.Helper()
	m.input.SetValue(line)
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	var done finished
	for _, job := range cmd().(tea.BatchMsg) {
		if result, ok := job().(finished); ok {
			done = result
			m.Update(result)
		}
	}
	if done.query != line || done.saveErr != nil {
		t.Fatal(done)
	}
	return done
}

func TestConversationAcrossRoutesAndFailures(t *testing.T) {
	c, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}
	c.Strategies = []config.Strategy{{Name: "validation"}, {Name: "self", Weight: 1}}
	path := filepath.Join(t.TempDir(), "history.db")
	db, err := persistence.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var cloudInput []chat.Message
	var offline bool
	var localCalls int
	local := responder(func(_ context.Context, m []chat.Message) (chat.Answer, error) {
		localCalls++
		if m[0].Role == "system" {
			return chat.Answer{Text: `{"check":"A required detail is missing.","grounded":false,"verdict":"incorrect","score":0.2}`}, nil
		}
		return chat.Answer{Text: "private draft"}, nil
	})
	cloud := responder(func(_ context.Context, m []chat.Message) (chat.Answer, error) {
		cloudInput = m
		if offline {
			return chat.Answer{}, errors.New("cloud offline")
		}
		return chat.Answer{Text: "published answer"}, nil
	})
	e := &inference.Engine{Local: local, Cloud: cloud, Evaluator: evaluation.New(c.Strategies, local), Config: c}
	m := New(t.Context(), e, db, slog.Default())
	first := submit(t, m, "question").result
	if first.Record.Route != "escalate" || first.Answer != "published answer" || strings.Contains(format(first, true), "private draft") || len(cloudInput) != 1 {
		t.Fatal(first, cloudInput)
	}
	m.command("/local")
	second := submit(t, m, "follow up").result
	if second.Record.Cloud != nil || second.Answer != "private draft" {
		t.Fatal(second)
	}
	m.command("/cloud")
	calls := localCalls
	third := submit(t, m, "third question").result
	want := []chat.Message{{Role: "user", Content: "question"}, {Role: "assistant", Content: "published answer"}, {Role: "user", Content: "follow up"}, {Role: "assistant", Content: "private draft"}, {Role: "user", Content: "third question"}}
	if !reflect.DeepEqual(cloudInput, want) || third.Record.Local != nil || calls != localCalls {
		t.Fatal(cloudInput, third)
	}
	offline = true
	m.command("/auto")
	failed := submit(t, m, "failure").result
	if failed.Answer != "" || failed.Record.Error == "" || len(m.history.Messages()) != 6 {
		t.Fatal(failed)
	}
	if m.stats.Requests != 4 || m.stats.Escalations != 2 || m.stats.Failures != 1 || m.stats.Local != 1 || m.stats.Cloud != 2 {
		t.Fatal(m.stats)
	}
	m.command("/clear")
	if len(m.history.Messages()) != 0 {
		t.Fatal("clear")
	}
	reopened, err := persistence.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	rows, err := reopened.Recent(t.Context(), 10)
	if err != nil || len(rows) != 4 || rows[0].Error == "" || rows[3].Route != "escalate" {
		t.Fatal(rows, err)
	}
}
