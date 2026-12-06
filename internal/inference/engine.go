// Package inference coordinates a single turn. It has no conversation or UI state.
package inference

import (
	"cmp"
	"context"
	"errors"
	"strings"
	"time"

	"github.com/microsoft/agent-framework-go/tool"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"

	"operator/config"
	"operator/internal/chat"
	"operator/internal/evaluation"
	"operator/internal/memory"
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

type ToolUse struct {
	Timing      string        `json:"timing,omitempty"`
	Name        string        `json:"name"`
	Status      string        `json:"status"`
	Request     *Call         `json:"request,omitempty"`
	Lookup      time.Duration `json:"lookup_ns,omitempty"`
	TurnIDs     []int64       `json:"turn_ids,omitempty"`
	PromptBytes int           `json:"prompt_bytes,omitempty"`
}
type Record struct {
	Tool           *ToolUse           `json:"tool,omitempty"`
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

func call(ctx context.Context, provider, model string, p chat.Provider, msgs []chat.Message, schema tool.SchemaTool) (chat.Answer, *Call, error) {
	ctx, span := otel.Tracer("operator").Start(ctx, "inference."+provider)
	defer span.End()
	start := time.Now()
	var a chat.Answer
	var err error
	if tp, ok := p.(chat.ToolProvider); ok && schema != nil {
		a, err = tp.GenerateWithTool(ctx, msgs, schema)
	} else {
		a, err = p.Generate(ctx, msgs)
		a.ToolsUnavailable = schema != nil
	}
	stats := &Call{Provider: provider, Model: cmp.Or(a.Model, model), Duration: time.Since(start), Usage: a.Usage}
	span.SetAttributes(attribute.String("model", stats.Model))
	if err != nil {
		span.SetStatus(codes.Error, "provider failed")
	}
	return a, stats, err
}

// Each turn can perform one read-only lookup. Both providers and the evaluator
// see the same retrieved evidence, even if routing changes after the lookup.
type turn struct {
	msgs   []chat.Message
	search tool.FuncTool
	usage  *ToolUse
	budget int
}

func (t *turn) generate(ctx context.Context, provider, model string, p chat.Provider) (chat.Answer, *Call, error) {
	a, c, err := call(ctx, provider, model, p, t.msgs, t.search)
	if err != nil {
		return a, c, err
	}
	if len(a.ToolCalls) == 0 {
		if a.ToolsUnavailable && t.search != nil {
			t.usage.Status = "unsupported"
		} else if t.search != nil {
			t.usage.Status = "skipped"
		}
		return a, c, nil
	}
	if t.search == nil || len(a.ToolCalls) != 1 || a.ToolCalls[0].Name != memory.Name {
		return chat.Answer{}, c, errors.New("unexpected tool call")
	}
	start := time.Now()
	lookupCtx, span := otel.Tracer("operator").Start(ctx, "tool.search_memory")
	msgs, ids, err := memory.Enrich(lookupCtx, t.search, a.ToolCalls[0].Arguments, t.msgs, t.budget)
	t.search = nil
	if err != nil {
		span.SetStatus(codes.Error, "lookup failed")
	}
	span.SetAttributes(attribute.Int("matches", len(ids)))
	span.End()
	t.usage.Lookup = time.Since(start)
	if err != nil {
		t.usage.Status = "failed"
		return chat.Answer{}, c, errors.New("search_memory could not supply evidence")
	}
	t.msgs = msgs
	t.usage.Status = "searched"
	t.usage.Request = c
	t.usage.TurnIDs = ids
	for _, m := range msgs {
		t.usage.PromptBytes += len(m.Content)
	}
	final, second, err := call(ctx, provider, model, p, msgs, nil)
	if err == nil && len(final.ToolCalls) > 0 {
		err = errors.New("unexpected second tool call")
	}
	return final, second, err
}

func (e *Engine) Run(ctx context.Context, msgs []chat.Message, mode string, threshold float64) Result {
	return e.RunWithMemory(ctx, msgs, mode, threshold, nil)
}

func (e *Engine) RunWithMemory(ctx context.Context, msgs []chat.Message, mode string, threshold float64, search tool.FuncTool) Result {
	return e.run(ctx, msgs, mode, threshold, search, nil)
}

// RunSession chooses when to retrieve using the same scope for either timing.
func (e *Engine) RunSession(ctx context.Context, msgs []chat.Message, mode string, threshold float64, query *memory.SessionQuery) Result {
	if query == nil {
		return e.Run(ctx, msgs, mode, threshold)
	}
	if e.Config.Memory.Timing == "before_invoke" {
		return e.run(ctx, msgs, mode, threshold, nil, query)
	}
	return e.RunWithMemory(ctx, msgs, mode, threshold, memory.New(query.Reader, query.Name, query.Version))
}

func (e *Engine) run(ctx context.Context, msgs []chat.Message, mode string, threshold float64, search tool.FuncTool, before *memory.SessionQuery) (result Result) {
	start := time.Now()
	r := &result.Record
	if search != nil {
		r.Tool = &ToolUse{Name: memory.Name, Status: "offered", Timing: "on_demand"}
	}
	turn := turn{msgs: msgs, search: search, usage: r.Tool, budget: e.Config.ContextBytes}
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
	if before != nil {
		use := &ToolUse{Name: memory.Name, Timing: "before_invoke", Status: "searched"}
		r.Tool = use
		lookupCtx, lookupSpan := otel.Tracer("operator").Start(ctx, "memory.before_invoke")
		started := time.Now()
		enriched, ids, err := before.BeforeInvoke(lookupCtx, msgs, turn.budget)
		use.Lookup = time.Since(started)
		if err != nil {
			use.Status = "failed"
			lookupSpan.SetStatus(codes.Error, "lookup failed")
		} else {
			turn.msgs = enriched
			use.TurnIDs = ids
			for _, m := range enriched {
				use.PromptBytes += len(m.Content)
			}
		}
		lookupSpan.SetAttributes(attribute.Int("matches", len(ids)))
		lookupSpan.End()
	}
	var a chat.Answer
	var err error
	var report evaluation.Report
	if mode != "cloud" && ctx.Err() == nil {
		a, r.Local, err = turn.generate(ctx, "ollama", e.Config.Local.Model, e.Local)
		if err == nil && ctx.Err() == nil {
			evalCtx, evalSpan := otel.Tracer("operator").Start(ctx, "operator.evaluate")
			t := time.Now()
			report = e.Evaluator.Evaluate(evalCtx, turn.msgs, a)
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
		a, r.Cloud, err = turn.generate(ctx, "openai-compatible", e.Config.Cloud.Model, e.Cloud)
		if price, ok := e.Config.Pricing[e.Config.Cloud.Model]; ok {
			calls := []*Call{r.Cloud}
			if r.Tool != nil && r.Tool.Request != nil && r.Tool.Request.Provider == r.Cloud.Provider {
				calls = append(calls, r.Tool.Request)
			}
			var cost float64
			for _, c := range calls {
				if c.Usage.Input == nil || c.Usage.Output == nil {
					r.Cost = nil
					break
				}
				cost += (float64(*c.Usage.Input)*(*price.Input) + float64(*c.Usage.Output)*(*price.Output)) / 1e6
				r.Cost = &cost
			}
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
