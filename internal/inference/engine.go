// Package inference coordinates a single turn. It has no conversation or UI state.
package inference

import (
	"cmp"
	"context"
	"errors"
	"strings"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	"operator/config"
	"operator/internal/chat"
	"operator/internal/evaluation"
	"operator/internal/routing"
)

type Evaluator interface {
	Evaluate(context.Context, []chat.Message, chat.Answer) evaluation.Report
}

type Engine struct {
	Local, Cloud chat.Provider
	Evaluator    Evaluator
	Config       config.Config
}

type Call struct {
	Model    string        `json:"model"`
	Provider string        `json:"provider"`
	Duration time.Duration `json:"duration_ns"`
	Usage    chat.Usage    `json:"usage"`
}

type Record struct {
	At             time.Time          `json:"at"`
	Mode           string             `json:"mode"`
	Threshold      float64            `json:"threshold"`
	Route          string             `json:"route"`
	Reason         string             `json:"reason"`
	Selected       string             `json:"selected,omitempty"`
	Local          *Call              `json:"local,omitempty"`
	Cloud          *Call              `json:"cloud,omitempty"`
	Evaluation     *evaluation.Report `json:"evaluation,omitempty"`
	EvaluationTime time.Duration      `json:"evaluation_ns,omitempty"`
	Total          time.Duration      `json:"total_ns"`
	Cost           *float64           `json:"estimated_usd,omitempty"`
	Error          string             `json:"error,omitempty"`
}

type Result struct {
	Answer string
	Record Record
}

func call(ctx context.Context, provider, model string, p chat.Provider, msgs []chat.Message) (chat.Answer, *Call, error) {
	ctx, span := otel.Tracer("operator").Start(ctx, "inference."+provider)
	defer span.End()
	start := time.Now()
	a, err := p.Generate(ctx, msgs)
	stats := &Call{Provider: provider, Model: cmp.Or(a.Model, model), Duration: time.Since(start), Usage: a.Usage}
	span.SetAttributes(attribute.String("model", stats.Model))
	if err != nil {
		span.SetStatus(codes.Error, "provider failed")
	}
	return a, stats, err
}

func (e *Engine) Run(ctx context.Context, msgs []chat.Message, mode string, threshold float64) (result Result) {
	start := time.Now()
	r := &result.Record
	r.At = start.UTC()
	r.Mode = mode
	r.Threshold = threshold
	ctx, span := otel.Tracer("operator").Start(ctx, "operator.turn")
	defer func() {
		r.Total = time.Since(start)
		span.SetAttributes(attribute.String("route", r.Route), attribute.String("mode", mode))
		if r.Error != "" {
			span.SetStatus(codes.Error, "turn failed")
		}
		span.End()
	}()
	var a chat.Answer
	var err error
	var report evaluation.Report
	if mode != "cloud" {
		a, r.Local, err = call(ctx, "ollama", e.Config.Local.Model, e.Local, msgs)
		if err == nil && ctx.Err() == nil {
			evalCtx, evalSpan := otel.Tracer("operator").Start(ctx, "operator.evaluate")
			t := time.Now()
			report = e.Evaluator.Evaluate(evalCtx, msgs, a)
			r.EvaluationTime = time.Since(t)
			evalSpan.End()
			r.Evaluation = &report
		}
	}
	if ctx.Err() != nil {
		r.Route = "failed"
		r.Error = ctx.Err().Error()
		r.Reason = "request canceled"
		return
	}
	d := routing.Decide(mode, threshold, report, err)
	r.Route = d.Route
	r.Reason = d.Reason
	switch d.Route {
	case "local":
		result.Answer = a.Text
		r.Selected = "local"
	case "failed":
		r.Error = d.Reason
	default:
		a, r.Cloud, err = call(ctx, "openai-compatible", e.Config.Cloud.Model, e.Cloud, msgs)
		u := r.Cloud.Usage
		if price, ok := e.Config.Pricing[e.Config.Cloud.Model]; ok && u.Input != nil && u.Output != nil {
			inputCost := float64(*u.Input) * (*price.Input)
			outputCost := float64(*u.Output) * (*price.Output)
			cost := (inputCost + outputCost) / 1e6
			r.Cost = &cost
		}
		if err == nil && ctx.Err() != nil {
			err = ctx.Err()
		}
		if err == nil && strings.TrimSpace(a.Text) == "" {
			err = errors.New("cloud returned empty text")
		}
		if err != nil {
			r.Error = err.Error()
			return
		}
		result.Answer = a.Text
		r.Selected = "cloud"
	}
	return
}
