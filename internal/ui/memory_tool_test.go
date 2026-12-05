package ui

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"operator/config"
	"operator/internal/chat"
	"operator/internal/evaluation"
	"operator/internal/inference"
	"operator/internal/persistence"
	"operator/internal/provider"
)

// Drive a real UI turn through the pinned SDK and both HTTP protocols.
func TestMemoryToolAcrossProviders(t *testing.T) {
	for _, mode := range []string{"auto", "cloud"} {
		t.Run(mode, func(t *testing.T) {
			ctx := t.Context()
			db, err := persistence.Open(":memory:")
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			for _, name := range []string{"private", "current"} {
				s, err := db.OpenSession(ctx, name, 1)
				if err != nil {
					t.Fatal(err)
				}
				text := "transfer belongs to the blue team"
				if name == "private" {
					text = "transfer belongs to OTHER_SESSION"
				}
				if err := db.SaveSessionTurn(ctx, s, chat.Turn{User: strings.Repeat("padding ", 80) + text, Assistant: "ack"}); err != nil {
					t.Fatal(err)
				}
			}
			var localCalls, cloudCalls int
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				var req struct {
					Tools    []struct{ Function struct{ Name string } }
					Messages []chat.Message
				}
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
					return
				}
				sent := req.Messages[len(req.Messages)-1].Content
				if strings.Contains(sent, "OTHER_SESSION") {
					t.Error("out-of-session evidence")
				}
				if r.URL.Path == "/api/chat" {
					localCalls++
					if len(req.Tools) > 0 {
						fmt.Fprint(w, `{"done":true,"message":{"tool_calls":[{"function":{"name":"search_memory","arguments":{"query":"transfer"}}}]}}`)
					} else {
						if !strings.Contains(sent, "blue team") {
							t.Error("missing local evidence")
						}
						// An incomplete local answer triggers cloud escalation.
						fmt.Fprint(w, `{"done":true,"done_reason":"length","message":{"content":"partial"}}`)
					}
					return
				}
				cloudCalls++
				if len(req.Tools) > 0 {
					if mode != "cloud" || req.Tools[0].Function.Name != "search_memory" {
						t.Error("unexpected tool", mode, req.Tools)
					}
					fmt.Fprint(w, `{"id":"1","model":"cloud","choices":[{"finish_reason":"tool_calls","message":{"role":"assistant","tool_calls":[{"id":"lookup","type":"function","function":{"name":"search_memory","arguments":"{\"query\":\"transfer\"}"}}]}}],"usage":{"prompt_tokens":10,"completion_tokens":2}}`)
					return
				}
				if !strings.Contains(sent, `"turn_id":1`) || !strings.Contains(sent, "blue team") || strings.Contains(sent, "partial") {
					t.Error("wrong escalated evidence", sent)
				}
				fmt.Fprint(w, `{"id":"2","model":"cloud","choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"blue team (turn 1)"}}],"usage":{"prompt_tokens":10,"completion_tokens":2}}`)
			}))
			defer srv.Close()
			cfg, err := config.Load("")
			if err != nil {
				t.Fatal(err)
			}
			cfg.Local.Endpoint, cfg.Cloud.Endpoint = srv.URL, srv.URL+"/v1"
			t.Setenv("OPERATOR_TEST_KEY", "fixture")
			cfg.Cloud.KeyEnv = "OPERATOR_TEST_KEY"
			cfg.Mode = mode
			e := &inference.Engine{Local: provider.NewOllama(cfg.Local, false), Cloud: provider.NewCloud(cfg.Cloud), Config: cfg, Evaluator: evaluation.New([]config.Strategy{{Name: "validation", Weight: 1}}, nil)}
			m := New(ctx, e, db, slog.Default())
			if err := m.OpenSession("current"); err != nil {
				t.Fatal(err)
			}
			res := submit(t, m, "Who handles the transfer?").result
			r := res.Record
			if r.Selected != "cloud" || r.Tool == nil || r.Tool.Status != "searched" || r.Tool.Request == nil || len(r.Tool.TurnIDs) != 1 || r.Tool.TurnIDs[0] != 1 || r.Tool.PromptBytes > cfg.ContextBytes || !strings.Contains(format(res, false), "turn IDs [1]") {
				t.Fatal(res)
			}
			if mode == "auto" && (localCalls != 2 || cloudCalls != 1) || mode == "cloud" && (localCalls != 0 || cloudCalls != 2) {
				t.Fatal(localCalls, cloudCalls)
			}
			expected := float64(cloudCalls) * (10*.75 + 2*4.50) / 1e6
			if r.Cost == nil || math.Abs(*r.Cost-expected) > 1e-12 {
				t.Fatal("incorrect total cloud cost", r.Cost, expected)
			}
		})
	}
}
