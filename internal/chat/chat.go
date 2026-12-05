// Package chat contains the data shared by providers and the routing pipeline.
package chat

import (
	"context"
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

func (h *History) Prompt(query string) []Message { return append(h.Messages(), Message{"user", query}) }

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
