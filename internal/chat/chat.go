// Package chat contains the data shared by providers and the routing pipeline.
package chat

import (
	"context"
	"slices"
	"time"

	"github.com/microsoft/agent-framework-go/tool"
)

type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type History struct {
	turns   []Message
	limit   int
	summary Summary
}

func NewHistory(limit int) *History { return &History{limit: limit} }

func (h *History) Messages() []Message { return slices.Clone(h.turns) }

// Turn contains one accepted exchange.
type Turn struct {
	User, Assistant string
}

type Session struct {
	Name    string
	Version int64
	Note    string
	Summary Summary
	Turns   []Message
}

func (h *History) Restore(turns []Message, summary Summary) {
	h.Clear()
	h.summary = summary
	for i := 0; i+1 < len(turns); i += 2 {
		h.Commit(turns[i].Content, turns[i+1].Content)
	}
}

func (h *History) Commit(query, answer string) {
	h.turns = append(h.turns, Message{"user", query}, Message{"assistant", answer})
	if len(h.turns)/2 > h.limit {
		if h.limit > 0 {
			h.summary.Add(h.turns[0].Content, h.turns[1].Content)
		}
		h.turns = slices.Clone(h.turns[2:])
	}
}

func (h *History) Clear() {
	h.turns = nil
	h.summary = Summary{}
}

func (h *History) Summary() Summary { return h.summary }

type Alternative struct {
	Logprob *float64 `json:"logprob"`
}

type Token struct {
	Logprob *float64      `json:"logprob"`
	Top     []Alternative `json:"top_logprobs"`
}

type Usage struct {
	Input      *int64        `json:"input,omitempty"`
	Output     *int64        `json:"output,omitempty"`
	Generation time.Duration `json:"generation_ns,omitempty"`
}

type Answer struct {
	Text, Model, Finish string
	Usage               Usage
	Tokens              []Token
	ToolCalls           []ToolCall
	ToolsUnavailable    bool
}

type Provider interface {
	Generate(context.Context, []Message) (Answer, error)
}

type ToolCall struct{ Name, Arguments string }

type ToolProvider interface {
	GenerateWithTool(context.Context, []Message, tool.SchemaTool) (Answer, error)
}
