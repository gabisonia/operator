package config

import (
	"bytes"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

//go:embed example.yaml
var defaults []byte

type Local struct {
	Hosting   string
	Endpoint  string
	Model     string
	KeepAlive string `yaml:"keep_alive"`
	Timeout   time.Duration
}

type Cloud struct {
	Endpoint, Model string
	KeyEnv          string `yaml:"key_env"`
	Timeout         time.Duration
}

type Strategy struct {
	Name   string
	Weight float64
}

type Price struct{ Input, Output *float64 }

type Memory struct {
	Timing         string
	Search         string
	EmbeddingModel string `yaml:"embedding_model"`
}

type Config struct {
	Memory       Memory `json:",omitzero"`
	Mode         string
	Local        Local
	Cloud        Cloud
	Threshold    float64
	Strategies   []Strategy
	HistoryTurns int `yaml:"history_turns"`
	ContextBytes int `yaml:"context_bytes"`
	Database     string
	Pricing      map[string]Price
	Logging      struct{ File, Level string }
	Telemetry    struct {
		TraceFile string `yaml:"trace_file"`
	}
}

// LoadProject uses operator.yaml in dir when present, otherwise the embedded defaults.
func LoadProject(dir string) (Config, error) {
	path := filepath.Join(dir, "operator.yaml")
	if _, err := os.Stat(path); os.IsNotExist(err) {
		return Load("")
	} else if err != nil {
		return Config{}, err
	}
	return Load(path)
}

func Load(path string) (Config, error) {
	var c Config
	if err := yaml.Unmarshal(defaults, &c); err != nil {
		return c, err
	}
	if path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return c, err
		}
		d := yaml.NewDecoder(bytes.NewReader(b))
		d.KnownFields(true)
		if err = d.Decode(&c); err != nil {
			return c, err
		}
		var extra any
		if err = d.Decode(&extra); err != io.EOF {
			return c, errors.New("expected one YAML document")
		}
	}
	if endpoint := os.Getenv("OPERATOR_OLLAMA_ENDPOINT"); endpoint != "" {
		c.Local.Endpoint = endpoint
	}
	if endpoint := os.Getenv("OPERATOR_CLOUD_ENDPOINT"); endpoint != "" {
		c.Cloud.Endpoint = endpoint
	}
	return c, c.Validate()
}

func Unit(v float64) bool { return v >= 0 && v <= 1 }

func endpoint(s string) bool {
	u, e := url.Parse(s)
	return e == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && u.User == nil && u.RawQuery == "" && u.Fragment == ""
}

func (c Config) Validate() error {
	if c.Memory.Timing != "on_demand" && c.Memory.Timing != "before_invoke" {
		return errors.New("memory.timing must be on_demand or before_invoke")
	}
	if c.Memory.Search != "keyword" && c.Memory.Search != "hybrid" {
		return errors.New("memory.search must be keyword or hybrid")
	}
	if strings.TrimSpace(c.Memory.EmbeddingModel) == "" {
		return errors.New("memory.embedding_model is required")
	}
	if c.Local.Hosting != "docker" && c.Local.Hosting != "native" {
		return errors.New("local.hosting must be docker or native")
	}
	if c.Mode != "local" && c.Mode != "cloud" && c.Mode != "auto" {
		return errors.New("mode must be auto, local or cloud")
	}
	if !endpoint(c.Local.Endpoint) || !endpoint(c.Cloud.Endpoint) {
		return errors.New("endpoints must be HTTP(S) base URLs without credentials, query or fragment")
	}
	if strings.TrimSpace(c.Local.Model) == "" || strings.TrimSpace(c.Cloud.Model) == "" {
		return errors.New("model names are required")
	}
	if c.ContextBytes < 1 {
		return errors.New("context_bytes must be positive")
	}
	if c.Local.Timeout <= 0 || c.Cloud.Timeout <= 0 || c.HistoryTurns < 0 {
		return errors.New("timeouts must be positive and history_turns nonnegative")
	}
	if c.Local.KeepAlive != "-1" {
		v, e := time.ParseDuration(c.Local.KeepAlive)
		if e != nil || v <= 0 {
			return errors.New("keep_alive must be -1 or a positive duration")
		}
	}
	if !Unit(c.Threshold) {
		return errors.New("threshold must be in [0,1]")
	}
	seen := map[string]bool{}
	total := 0.0
	for _, s := range c.Strategies {
		switch s.Name {
		case "validation", "self", "logprob", "entropy":
		default:
			return fmt.Errorf("unknown strategy %q", s.Name)
		}
		if seen[s.Name] || s.Weight < 0 || math.IsNaN(s.Weight) || math.IsInf(s.Weight, 0) {
			return fmt.Errorf("duplicate strategy or invalid weight for %q", s.Name)
		}
		seen[s.Name] = true
		total += s.Weight
	}
	if !seen["validation"] || total <= 0 || math.IsInf(total, 0) {
		return errors.New("strategies require validation and a positive finite total weight")
	}
	for model, p := range c.Pricing {
		for _, r := range []*float64{p.Input, p.Output} {
			if r == nil || *r < 0 || math.IsNaN(*r) || math.IsInf(*r, 0) {
				return fmt.Errorf("pricing for %s needs finite nonnegative input and output rates", model)
			}
		}
	}
	var level slog.Level
	return level.UnmarshalText([]byte(c.Logging.Level))
}
