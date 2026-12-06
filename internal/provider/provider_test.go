package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"operator/config"
	"operator/internal/chat"
	"operator/internal/memory"
)

var prompt = []chat.Message{{Role: "user", Content: "question"}}

func localConfig(endpoint string) config.Local {
	return config.Local{Endpoint: endpoint, Model: "test", KeepAlive: "-1", Timeout: 3 * time.Second}
}

func TestOllamaCapabilityFallback(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req ollamaRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if req.KeepAlive != float64(-1) || req.Stream {
			t.Errorf("unexpected flags: %+v", req)
		}
		if r.URL.Path == "/api/generate" {
			if len(req.Messages) != 0 {
				t.Error(req)
			}
			fmt.Fprint(w, `{"done":true,"done_reason":"load"}`)
			return
		}
		calls.Add(1)
		if r.URL.Path != "/api/chat" || len(req.Messages) != 1 {
			t.Error(req)
		}
		if req.Logprobs {
			http.Error(w, "logprobs unsupported", 400)
			return
		}
		fmt.Fprint(w, `{"done":true,"model":"test","message":{"role":"assistant","content":"answer"}}`)
	}))
	defer server.Close()
	p := NewOllama(localConfig(server.URL), true)
	if e := p.Preload(t.Context()); e != nil {
		t.Fatal(e)
	}
	a, e := p.Generate(t.Context(), prompt)
	if e != nil || a.Text != "answer" || calls.Load() != 2 || a.Usage.Output != nil || len(a.Tokens) != 0 {
		t.Fatal(a, e, calls.Load())
	}
}

func TestOllamaFailures(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
	}{{500, "outage"}, {200, "invalid"}, {200, `{"done":false}`}, {200, `{"error":"bad model"}`}} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(tc.status); fmt.Fprint(w, tc.body) }))
		_, err := NewOllama(localConfig(s.URL), false).Generate(t.Context(), prompt)
		s.Close()
		if err == nil {
			t.Fatal(tc)
		}
	}
	release := make(chan struct{})
	s := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-release }))
	defer s.Close()
	defer close(release)
	c := localConfig(s.URL)
	c.Timeout = 30 * time.Millisecond
	_, err := NewOllama(c, false).Generate(t.Context(), prompt)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}

func TestCloudFailuresAndMissingCounts(t *testing.T) {
	var status atomic.Int32
	status.Store(200)
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(int(status.Load()))
		if status.Load() == 200 {
			fmt.Fprint(w, `{"id":"r","model":"cloud","choices":[{"index":0,"message":{"role":"assistant","content":"hi"},"finish_reason":"stop"}],"usage":{"completion_tokens":0}}`)
		} else {
			fmt.Fprint(w, `{"error":{"message":"failed"}}`)
		}
	}))
	defer s.Close()
	c := config.Cloud{Endpoint: s.URL, Model: "cloud", Timeout: time.Second}
	p := NewCloud(c)
	a, e := p.Generate(t.Context(), prompt)
	if e != nil || a.Text != "hi" || a.Usage.Input != nil || a.Usage.Output == nil || *a.Usage.Output != 0 {
		t.Fatal(a, e)
	}
	status.Store(429)
	if _, e = p.Generate(t.Context(), prompt); e == nil {
		t.Fatal("missing 429")
	}
	c.KeyEnv = "OPERATOR_TEST_API_KEY"
	t.Setenv(c.KeyEnv, "")
	if _, e = NewCloud(c).Generate(t.Context(), prompt); e == nil {
		t.Fatal("missing key accepted")
	}
}

func TestOllamaWithoutToolsStillAnswers(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req ollamaRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		requests.Add(1)
		if len(req.Tools) > 0 {
			http.Error(w, "model does not support tools", 400)
			return
		}
		fmt.Fprint(w, `{"done":true,"message":{"content":"plain answer"}}`)
	}))
	defer server.Close()
	p := NewOllama(localConfig(server.URL), false)
	a, err := p.GenerateWithTool(t.Context(), prompt, memory.New(nil, "test", 1))
	if err != nil || a.Text != "plain answer" || !a.ToolsUnavailable || requests.Load() != 2 {
		t.Fatal(a, err, requests.Load())
	}
}

func TestJudgeStructuredReviewAndUsage(t *testing.T) {
	for _, valid := range []bool{true, false} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var request ollamaRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Error(err)
				return
			}
			var schema struct{ Required []string }
			if err := json.Unmarshal(request.Format, &schema); err != nil || len(schema.Required) != 4 {
				t.Errorf("missing review schema: %s", request.Format)
			}
			review := `{"grounded":true,"score":0.8,"check":"matches","verdict":"supported"}`
			if !valid {
				review = `{"score":0.8,"grounded":42}`
			}
			fmt.Fprintf(w, `{"done":true,"done_reason":"stop","eval_count":9,"message":{"content":%q}}`, review)
		}))
		a, err := NewOllamaJudge(localConfig(server.URL)).Generate(t.Context(), prompt)
		server.Close()
		if err != nil || a.Review == nil || a.Usage.Output == nil || *a.Usage.Output != 9 {
			t.Fatal(a, err)
		}
		if valid && (a.Review.Score == nil || *a.Review.Score != 0.8 || a.Review.Verdict != "supported") {
			t.Fatal(a.Review)
		}
		if !valid && a.Review.Score != nil {
			t.Fatal("partial review escaped decoding", a.Review)
		}
	}
}
