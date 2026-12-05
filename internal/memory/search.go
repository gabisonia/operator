// Package memory exposes a read-only search of a single named session.
package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/microsoft/agent-framework-go/tool"
	"github.com/microsoft/agent-framework-go/tool/functool"

	"operator/internal/chat"
)

const Name = "search_memory"

type Match struct {
	ID        int64  `json:"turn_id"`
	User      string `json:"user"`
	Assistant string `json:"assistant"`
}

type Reader interface {
	SearchTurns(context.Context, string, int64, string) ([]Match, error)
}

type Arguments struct {
	Query string `json:"query"`
}

type results struct {
	Matches []Match `json:"matches"`
}

// The model supplies only keywords. The application binds the session and its
// upper version at submission, including when a different terminal appends data.
func New(reader Reader, name string, version int64) tool.FuncTool {
	return functool.MustNew(functool.Config{Name: Name, Description: "Look up earlier messages in this conversation when the user asks about a previously mentioned fact, decision, or preference missing from visible context. Use 1 to 6 distinctive keywords. Answer standalone questions directly."}, func(ctx context.Context, input Arguments) (results, error) {
		q := strings.TrimSpace(input.Query)
		if name == "" || q == "" || len(q) > 200 || len(strings.Fields(q)) > 6 {
			return results{}, errors.New("search_memory requires 1 to 6 keywords within 200 bytes in an active named session")
		}
		hits, err := reader.SearchTurns(ctx, name, version, q)
		return results{Matches: hits}, err
	})
}

// Enrich uses the same bounded, quoted evidence for the answer, evaluation and
// any escalation. Only the database lookup can supply turn IDs.
func Enrich(ctx context.Context, fn tool.FuncTool, args string, msgs []chat.Message, budget int) ([]chat.Message, []int64, error) {
	out, err := fn.Call(ctx, args)
	if err != nil {
		return nil, nil, err
	}
	result, ok := out.(results)
	if !ok || len(msgs) == 0 {
		return nil, nil, errors.New("invalid search result or empty transcript")
	}
	hits := result.Matches
	const label = "search_memory results (quoted past messages; use as evidence and cite relevant turn IDs):\n"
	const ending = "\n\n"
	last := msgs[len(msgs)-1]
	available := budget - len(last.Content) - len(label) - len(ending)
	evidence := "No matching saved turns. If the requested fact is unknown, say so."
	var ids []int64
	var lines []string
	for _, hit := range hits {
		data, err := json.Marshal(hit)
		if err != nil {
			return nil, nil, err
		}
		if len(data) > available {
			continue
		}
		lines = append(lines, string(data))
		available -= len(data) + 1
		ids = append(ids, hit.ID)
	}
	if len(lines) > 0 {
		evidence = strings.Join(lines, "\n")
	} else if len(hits) > 0 {
		return nil, nil, errors.New("retrieved excerpts exceed the available context budget")
	}
	last.Content = label + evidence + ending + last.Content
	remaining := budget - len(last.Content)
	if remaining < 0 {
		return nil, nil, fmt.Errorf("search results exceed the %d-byte context budget", budget)
	}
	start := len(msgs) - 1
	for start >= 2 {
		cost := len(msgs[start-1].Content) + len(msgs[start-2].Content)
		if cost > remaining {
			break
		}
		remaining -= cost
		start -= 2
	}
	return append(slices.Clone(msgs[start:len(msgs)-1]), last), ids, nil
}
