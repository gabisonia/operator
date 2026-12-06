package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestLoad(t *testing.T) {
	t.Setenv("OPERATOR_OLLAMA_ENDPOINT", "")
	t.Setenv("OPERATOR_CLOUD_ENDPOINT", "")
	c, e := Load("")
	if e != nil || c.Mode != "auto" || c.Local.KeepAlive != "-1" || c.Local.Hosting != "docker" || c.Memory.Timing != "on_demand" || c.Memory.Search != "keyword" || c.Memory.EmbeddingModel != "nomic-embed-text" {
		t.Fatal(c, e)
	}
	p := filepath.Join(t.TempDir(), "operator.yaml")
	load := func(data string) (Config, error) {
		t.Helper()
		if e := os.WriteFile(p, []byte(data), 0600); e != nil {
			t.Fatal(e)
		}
		return Load(p)
	}
	if _, err := load("local: {hosting: other}"); err == nil {
		t.Fatal("accepted an unknown Ollama hosting mode")
	}
	c, e = load("local: {hosting: native, timeout: 3s}\nstrategies: [{name: validation, weight: 1}]\npricing: {small: {input: 1, output: 2}}")
	if e != nil || len(c.Strategies) != 1 || c.Local.Timeout != 3*time.Second || c.Local.Model == "" || c.Local.Hosting != "native" {
		t.Fatal(c, e)
	}
	for _, s := range []string{"memory: {timing: unknown}", "memory: {search: unknown}", "memory: {search: hybrid, embedding_model: ''}", "context_bytes: 0", "context_bytes: -5", "threshold: .nan", "threshold: 1.1", "mode: hybrid", "local: {endpoint: file:///a}", "cloud: {api_key: secret}", "local: {keep_alive: 0}", "cloud: {timeout: -2s}", "strategies: [{name: self, weight: 1}]", "strategies: [{name: validation, weight: 0}]", "strategies: [{name: validation, weight: 1}, {name: validation, weight: 1}]", "history_turns: -1", "pricing: {small: {input: 0}}", "mode: auto\n---\nmode: local"} {
		if _, err := load(s); err == nil {
			t.Errorf("accepted %s", s)
		}
	}
}

func TestProjectConfigAndAspireEndpoint(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("OPERATOR_OLLAMA_ENDPOINT", "")
	t.Setenv("OPERATOR_CLOUD_ENDPOINT", "")
	c, err := LoadProject(dir)
	if err != nil || c.Local.Model == "" {
		t.Fatal(c, err)
	}
	if err = os.WriteFile(filepath.Join(dir, "operator.yaml"), []byte("local: {model: custom:latest, endpoint: http://localhost:9000}"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err = LoadProject(dir)
	if err != nil || c.Local.Model != "custom:latest" || c.Local.Endpoint != "http://localhost:9000" {
		t.Fatal(c, err)
	}
	t.Setenv("OPERATOR_CLOUD_ENDPOINT", "https://example.org/v1")
	t.Setenv("OPERATOR_OLLAMA_ENDPOINT", "http://localhost:54321")
	c, err = LoadProject(dir)
	if err != nil || c.Local.Model != "custom:latest" || c.Local.Endpoint != "http://localhost:54321" || c.Cloud.Endpoint != "https://example.org/v1" {
		t.Fatal(c, err)
	}
	t.Setenv("OPERATOR_OLLAMA_ENDPOINT", "invalid")
	if _, err = LoadProject(dir); err == nil {
		t.Fatal("accepted invalid endpoint")
	}
}
