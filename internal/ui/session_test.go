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

func TestNamedMemoryAcrossRestartAndProviders(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.sqlite3")
	cfg, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}
	cfg.HistoryTurns = 1
	cfg.Strategies = []config.Strategy{{Name: "validation", Weight: 1}}
	var messages []chat.Message
	local := responder(func(_ context.Context, m []chat.Message) (chat.Answer, error) {
		messages = m
		return chat.Answer{Text: "local reply"}, nil
	})
	cloud := responder(func(_ context.Context, m []chat.Message) (chat.Answer, error) {
		messages = m
		if strings.HasSuffix(m[len(m)-1].Content, "simulate outage") {
			return chat.Answer{}, errors.New("offline")
		}
		return chat.Answer{Text: "cloud reply"}, nil
	})
	engine := &inference.Engine{Config: cfg, Local: local, Cloud: cloud, Evaluator: evaluation.New(cfg.Strategies, nil)}
	db, err := persistence.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	m := New(t.Context(), engine, db, slog.Default())
	submit(t, m, "temporary memory")
	names, err := db.Sessions(t.Context())
	if err != nil || len(names) != 0 {
		t.Fatal(names, err)
	}
	m.command("/session plan")
	m.command("/note Use short replies.")
	submit(t, m, "first detail")
	submit(t, m, "second detail")
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db, err = persistence.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	m = New(t.Context(), engine, db, slog.Default())
	if err := m.OpenSession("plan"); err != nil {
		t.Fatal(err)
	}
	m.command("/cloud")
	submit(t, m, "continue")
	if len(messages) != 3 || messages[0].Content != "second detail" || messages[1].Content != "local reply" || !strings.Contains(messages[2].Content, "User: first detail") || !strings.Contains(messages[2].Content, "Use short replies.") || !strings.HasSuffix(messages[2].Content, "continue") {
		t.Fatal(messages)
	}
	if failed := submit(t, m, "simulate outage").result; failed.Record.Selected != "" || failed.Record.Error == "" {
		t.Fatal(failed)
	}
	failedTurns, err := db.Recall(t.Context(), "plan", "simulate outage")
	if err != nil || len(failedTurns) != 0 {
		t.Fatal(failedTurns, err)
	}
	matches, err := db.Recall(t.Context(), "plan", "FIRST DETAIL")
	if err != nil || len(matches) != 1 || matches[0].Assistant != "local reply" {
		t.Fatal(matches, err)
	}
	if err = m.OpenSession("other"); err != nil {
		t.Fatal(err)
	}
	if len(m.history.Messages()) != 0 || m.session.Note != "" {
		t.Fatal(m.session)
	}
	matches, err = db.Recall(t.Context(), "other", "detail")
	if err != nil || len(matches) != 0 {
		t.Fatal(matches, err)
	}
	m.command("/session plan")
	m.command("/clear")
	state, err := db.OpenSession(t.Context(), "plan", 10)
	if err != nil || len(state.Turns) != 0 || state.Note != "" {
		t.Fatal(state, err)
	}
	names, err = db.Sessions(t.Context())
	if err != nil || !reflect.DeepEqual(names, []string{"other", "plan"}) {
		t.Fatal(names, err)
	}
}

func TestStaleSessionCannotUndoClear(t *testing.T) {
	path := filepath.Join(t.TempDir(), "history.sqlite3")
	db, err := persistence.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	second, err := persistence.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	a, err := db.OpenSession(t.Context(), "work", 2)
	if err != nil {
		t.Fatal(err)
	}
	b, err := second.OpenSession(t.Context(), "work", 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.ClearSession(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	if err := second.SaveSessionTurn(t.Context(), b, chat.Turn{User: "stale", Assistant: "old"}); err == nil {
		t.Fatal("stale write succeeded")
	}
	matches, err := db.Recall(t.Context(), "work", "stale")
	if err != nil || len(matches) != 0 {
		t.Fatal(matches, err)
	}
}
