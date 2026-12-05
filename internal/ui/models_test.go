package ui

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"operator/config"
	"operator/internal/chat"
	"operator/internal/inference"
	"operator/internal/persistence"
	"operator/internal/provider"
)

// Send model commands through the same Bubble Tea entry point as the terminal.
func enterCommand(m *Model, input string) tea.Cmd {
	m.input.SetValue(input)
	_, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	return cmd
}

func TestSwitchModelsDuringConversation(t *testing.T) {
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/tags" {
			fmt.Fprint(w, `{"models":[{"name":"z:3b"},{"name":"a:4b"}]}`)
			return
		}
		var body struct {
			Model     string
			KeepAlive any `json:"keep_alive"`
			Messages  []chat.Message
			Format    json.RawMessage
			Logprobs  bool
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
			return
		}
		switch r.URL.Path {
		case "/api/generate":
			requests = append(requests, "preload "+body.Model)
			if body.KeepAlive != float64(-1) {
				t.Error("wrong keep_alive", body.KeepAlive)
			}
			if body.Model == "missing" {
				http.NotFound(w, r)
				return
			}
			fmt.Fprint(w, `{"done":true}`)
		case "/api/chat":
			if len(body.Format) > 0 {
				requests = append(requests, "judge "+body.Model)
				fmt.Fprint(w, `{"done":true,"done_reason":"stop","message":{"content":"{\"check\":\"I cannot verify the result.\",\"grounded\":false,\"verdict\":\"uncertain\",\"score\":0.2}"}}`)
			} else {
				requests = append(requests, "local "+body.Model)
				if !body.Logprobs {
					t.Error("token evidence was disabled on switch")
				}
				fmt.Fprint(w, `{"done":true,"done_reason":"stop","message":{"content":"cobalt"}}`)
			}
		case "/v1/chat/completions":
			requests = append(requests, "cloud "+body.Model)
			var transcript strings.Builder
			for _, m := range body.Messages {
				transcript.WriteString(m.Content)
			}
			if !strings.Contains(transcript.String(), "What is my colour?") || !strings.Contains(transcript.String(), "cobalt") {
				t.Error("lost context", body.Messages)
			}
			fmt.Fprintf(w, `{"id":"example","model":%q,"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"Cobalt."}}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`, body.Model)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	cfg, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}
	cfg.Local.Endpoint, cfg.Cloud.Endpoint = server.URL, server.URL+"/v1"
	cfg.Cloud.KeyEnv = "OPERATOR_SWITCH_TEST_KEY"
	t.Setenv(cfg.Cloud.KeyEnv, "fixture")
	rate := 2.0
	cfg.Pricing["cloud-alt"] = config.Price{Input: &rate, Output: &rate}
	local, judge := inference.NewLocalPipeline(cfg)
	engine := &inference.Engine{Local: local, Cloud: provider.NewCloud(cfg.Cloud), Evaluator: judge, Config: cfg}
	db, err := persistence.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	m := New(t.Context(), engine, db, slog.Default())
	if err := m.OpenSession("switch"); err != nil {
		t.Fatal(err)
	}
	cmd := enterCommand(m, "/models")
	list := cmd().(modelCommandDone)
	m.Update(list)
	for _, want := range []string{"Auto (default, active) · /models auto", "a:4b\n  z:3b", "Try " + cfg.Local.Model + " first. Use " + cfg.Cloud.Model} {
		if !strings.Contains(list.message, want) {
			t.Fatal(list.message)
		}
	}
	cmd = enterCommand(m, "/local a:4b")
	if m.mode != "auto" || m.engine != engine || m.cancel == nil {
		t.Fatal("selection applied before preload")
	}
	m.Update(cmd())
	if m.mode != "local" || m.engine.Config.Local.Model != "a:4b" {
		t.Fatal(m.mode, m.engine.Config.Local)
	}
	first := submit(t, m, "What is my colour?").result
	if first.Record.Selected != "local" || first.Record.Local.Model != "a:4b" {
		t.Fatal(first)
	}
	enterCommand(m, "/cloud cloud-alt")
	second := submit(t, m, "Repeat the answer.").result
	if second.Record.Selected != "cloud" || second.Record.Cloud.Model != "cloud-alt" || second.Record.Cost == nil || *second.Record.Cost != 30.0/1e6 {
		t.Fatal(second)
	}
	enterCommand(m, "/threshold 0.8")
	list = enterCommand(m, "/models")().(modelCommandDone)
	m.Update(list)
	for _, want := range []string{"Auto (default)", "Cloud (active)", "Try a:4b first. Use cloud-alt", "below 0.8"} {
		if !strings.Contains(list.message, want) {
			t.Fatal(list.message)
		}
	}
	enterCommand(m, "/models auto")
	third := submit(t, m, "What did we decide?").result
	if third.Record.Mode != "auto" || third.Record.Route != "escalate" || third.Record.Cloud.Model != "cloud-alt" || third.Record.Local.Model != "a:4b" || m.session.Name != "switch" {
		t.Fatal(third)
	}
	if want := "preload a:4b,local a:4b,judge a:4b,cloud cloud-alt,local a:4b,judge a:4b,cloud cloud-alt"; strings.Join(requests, ",") != want {
		t.Fatal(requests)
	}
	current := m.engine
	cmd = enterCommand(m, "/local missing")
	m.Update(cmd())
	if m.engine != current || m.mode != "auto" || m.cancel != nil {
		t.Fatal("failed preload changed selection")
	}
	cmd = enterCommand(m, "/local z:3b")
	done := cmd() // cancel after the HTTP request succeeds but before the UI applies it
	m.Update(tea.KeyMsg{Type: tea.KeyCtrlC})
	m.Update(done)
	if m.engine != current || m.mode != "auto" || m.cancel != nil {
		t.Fatal("canceled switch was applied")
	}
}

func TestConfiguredStartupModeLabel(t *testing.T) {
	if got := modeMarkers("auto", "auto", "local"); got != " (active)" {
		t.Fatal(got)
	}
	if got := modeMarkers("local", "auto", "local"); got != " (default)" {
		t.Fatal(got)
	}
}
