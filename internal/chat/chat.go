// Package chat contains the data shared by providers and the routing pipeline.
package chat

import (
	"context"
	"time"

	"github.com/microsoft/agent-framework-go/agent"
	"github.com/microsoft/agent-framework-go/agent/compaction"
	"github.com/microsoft/agent-framework-go/message"

	"github.com/microsoft/agent-framework-go/tool"
)

type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type History struct {
	session agent.Session
	limit   int
	summary Summary
}

func NewHistory(limit int) *History { return &History{limit: limit} }

func (h *History) Messages() []Message {
	// Only Commit writes this private SDK session, using the native history type.
	turns, _ := h.session.InMemoryHistory("")
	var out []Message
	for _, m := range turns {
		out = append(out, Message{Role: string(m.Role), Content: m.String()})
	}
	return out
}

func (m Message) FrameworkMessage() *message.Message {
	msg := message.NewText(m.Content)
	msg.Role = message.Role(m.Role)
	return msg
}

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
	if h.limit <= 0 {
		return
	}
	turns, _ := h.session.InMemoryHistory("")
	turns = append(turns, Message{"user", query}.FrameworkMessage(), Message{"assistant", answer}.FrameworkMessage())
	if len(turns)/2 > h.limit {
		window := compaction.SlidingWindowStrategy{Trigger: compaction.TurnsExceed(h.limit), MinimumPreservedTurns: &h.limit}
		index := compaction.CreateMessageIndex(turns, nil)
		// SlidingWindowStrategy operates synchronously on the index.
		_, _ = window.Compact(context.Background(), index)
		retained := index.IncludedMessages()
		for i := 0; i+1 < len(turns)-len(retained); i += 2 {
			h.summary.Add(turns[i].String(), turns[i+1].String())
		}
		turns = retained
	}
	_ = h.session.SetInMemoryHistory("", turns)
}

func (h *History) Clear() {
	h.session = agent.Session{}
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

type Review struct {
	Check    string   `json:"check"`
	Grounded *bool    `json:"grounded"`
	Verdict  string   `json:"verdict"`
	Score    *float64 `json:"score"`
}

type Answer struct {
	Review              *Review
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
