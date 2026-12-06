// Package memory exposes a read-only search of a single named session.
package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/microsoft/agent-framework-go/agent"
	"github.com/microsoft/agent-framework-go/agent/textsearch"
	"github.com/microsoft/agent-framework-go/message"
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
	sources, ids, err := boundedSources(result.Matches, budget-len(msgs[len(msgs)-1].Content))
	if err != nil {
		return nil, nil, err
	}
	evidence, err := formatSources(sources)
	if err != nil {
		return nil, nil, err
	}
	enriched, err := prependEvidence(msgs, evidence, budget)
	return enriched, ids, err
}

// SessionQuery binds a single submitted question to the visible session snapshot.
type SessionQuery struct {
	Reader   Reader
	Name     string
	Version  int64
	Question string
}

// BeforeInvoke executes the SDK context hook once at the routing boundary.
// Supplying only the raw question keeps notes, summaries and old turns out of the search.
func (s SessionQuery) BeforeInvoke(ctx context.Context, msgs []chat.Message, budget int) ([]chat.Message, []int64, error) {
	if len(msgs) == 0 || s.Name == "" {
		return msgs, nil, errors.New("missing named chat context")
	}
	var ids []int64
	var lookupErr error
	search := func(ctx context.Context, q string) ([]textsearch.Result, error) {
		hits, err := s.Reader.SearchTurns(ctx, s.Name, s.Version, q)
		if err != nil {
			lookupErr = err
			return nil, err
		}
		var sources []textsearch.Result
		sources, ids, lookupErr = boundedSources(hits, budget-len(msgs[len(msgs)-1].Content))
		return sources, lookupErr
	}
	provider := textsearch.NewContextProvider(search, textsearch.Config{SearchTime: textsearch.BeforeInvoke, ContextFormatter: formatSources})
	input := []*message.Message{message.NewText(s.Question)}
	out, _, err := provider.Invoking(ctx, agent.InvokingContext{Messages: input})
	if err != nil {
		return msgs, nil, err
	}
	// MAF treats retrieval failures as optional context. Preserve that distinction in the turn metrics.
	if lookupErr != nil {
		return msgs, nil, lookupErr
	}
	if len(out) == len(input) {
		return msgs, nil, nil
	}
	enriched, err := prependEvidence(msgs, out[len(input)].String(), budget)
	return enriched, ids, err
}

const evidenceLabel = "search_memory results (quoted past messages; use as evidence and cite relevant turn IDs):\n"

func boundedSources(hits []Match, room int) ([]textsearch.Result, []int64, error) {
	available := room - len(evidenceLabel) - 2
	var ids []int64
	var sources []textsearch.Result
	for _, hit := range hits {
		data, err := json.Marshal(hit)
		if err != nil {
			return nil, nil, err
		}
		if len(data) > available {
			continue
		}
		sources = append(sources, textsearch.Result{Text: string(data)})
		ids = append(ids, hit.ID)
		available -= len(data) + 1
	}
	if len(hits) > 0 && len(sources) == 0 {
		return nil, nil, errors.New("retrieved excerpts exceed the available context budget")
	}
	return sources, ids, nil
}

func formatSources(sources []textsearch.Result) (string, error) {
	lines := make([]string, 0, len(sources))
	for _, source := range sources {
		lines = append(lines, source.Text)
	}
	if len(lines) == 0 {
		lines = append(lines, "No matching saved turns. If the requested fact is unknown, say so.")
	}
	return evidenceLabel + strings.Join(lines, "\n") + "\n\n", nil
}

func prependEvidence(msgs []chat.Message, evidence string, budget int) ([]chat.Message, error) {
	last := msgs[len(msgs)-1]
	last.Content = evidence + last.Content
	remaining := budget - len(last.Content)
	if remaining < 0 {
		return nil, fmt.Errorf("search results exceed the %d-byte context budget", budget)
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
	return append(slices.Clone(msgs[start:len(msgs)-1]), last), nil
}
