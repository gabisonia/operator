package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// Run the benchmark entry point against both provider wire protocols.
func TestBenchmarkCommand(t *testing.T) {
	t.Setenv("OPERATOR_OLLAMA_ENDPOINT", "")
	t.Setenv("OPERATOR_CLOUD_ENDPOINT", "")
	var loads, local, cloud atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/generate":
			loads.Add(1)
			fmt.Fprint(w, `{"done":true}`)
		case "/api/chat":
			var body struct{ Messages []struct{ Content string } }
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.Messages) != 1 {
				t.Error("invalid input", body, err)
				return
			}
			local.Add(1)
			lp := "-0.01"
			if body.Messages[0].Content == "hard" {
				lp = "-3.4"
			}
			fmt.Fprintf(w, `{"done":true,"done_reason":"stop","model":"test-local","message":{"role":"assistant","content":"buffered"},"logprobs":[{"logprob":%s}],"eval_count":1,"eval_duration":100000000}`, lp)
		case "/v1/chat/completions":
			cloud.Add(1)
			if r.Header.Get("Authorization") != "Bearer test-integration" {
				t.Error("missing configured credential")
			}
			fmt.Fprint(w, `{"id":"r","model":"test-cloud","choices":[{"index":0,"finish_reason":"stop","message":{"role":"assistant","content":"replacement"}}],"usage":{"prompt_tokens":2,"completion_tokens":1}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	dataset := filepath.Join(dir, "rows.jsonl")
	trace := filepath.ToSlash(filepath.Join(dir, "trace.json"))
	t.Setenv("OPERATOR_TEST_KEY", "test-integration")
	cfg := fmt.Sprintf("local: {endpoint: %q, model: test-local}\ncloud: {endpoint: %q, model: test-cloud, key_env: OPERATOR_TEST_KEY}\nstrategies: [{name: validation, weight: 0}, {name: logprob, weight: 1}]\npricing: {test-cloud: {input: 1, output: 2}}\ntelemetry: {trace_file: %q}\n", server.URL, server.URL+"/v1", trace)
	if err := os.WriteFile(path, []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dataset, []byte("{\"prompt\":\"easy\",\"expected_escalation\":false}\n{\"prompt\":\"hard\",\"expected_escalation\":true}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), []string{"benchmark", "-dataset", dataset, "-config", path}); err != nil {
		t.Fatal(err)
	}
	if loads.Load() != 1 || local.Load() != 2 || cloud.Load() != 1 {
		t.Fatal(loads.Load(), local.Load(), cloud.Load())
	}
	data, err := os.ReadFile(trace)
	if err != nil || !strings.Contains(string(data), "operator.turn") || strings.Contains(string(data), "test-integration") {
		t.Fatal("invalid trace file", err)
	}
}
