// Package chat contains the data shared by providers and the routing pipeline.
package chat

import (
	"context"
	"fmt"
	"slices"
	"time"
)

type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type History struct {
	turns []Message
	limit int
}

func NewHistory(limit int) *History { return &History{limit: limit} }

func (h *History) Messages() []Message { return slices.Clone(h.turns) }

// Prompt retains a contiguous suffix of whole turns. The current request and
// explicitly pinned user note take precedence over older conversation.
func (h *History) Prompt(query, note string, budget int) ([]Message, error) {
	if note != "" {
		query = "Pinned user note:\n" + note + "\n\nCurrent request:\n" + query
	}
	remaining := budget - len(query)
	if remaining < 0 {
		return nil, fmt.Errorf("current request and pinned note exceed the %d-byte context budget", budget)
	}
	start := len(h.turns)
	for start >= 2 {
		size := len(h.turns[start-2].Content) + len(h.turns[start-1].Content)
		if size > remaining {
			break
		}
		remaining -= size
		start -= 2
	}
	messages := slices.Clone(h.turns[start:])
	return append(messages, Message{"user", query}), nil
}

// Turn contains one accepted exchange.
type Turn struct {
	User, Assistant string
}

type Session struct {
	Name    string
	Version int64
	Note    string
	Turns   []Message
}

func (h *History) Restore(turns []Message) {
	h.Clear()
	for i := 0; i+1 < len(turns); i += 2 {
		h.Commit(turns[i].Content, turns[i+1].Content)
	}
}

func (h *History) Commit(query, answer string) {
	h.turns = append(h.turns, Message{"user", query}, Message{"assistant", answer})
	if len(h.turns)/2 > h.limit {
		h.turns = slices.Clone(h.turns[2:])
	}
}

func (h *History) Clear() { h.turns = nil }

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
}

type Provider interface {
	Generate(context.Context, []Message) (Answer, error)
}
