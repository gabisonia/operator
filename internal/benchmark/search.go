package benchmark

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"operator/internal/inference"
	"operator/internal/memory"
	"operator/internal/persistence"
	"operator/internal/provider"
)

// Fixed tool arguments recorded in the Mellum memory benchmark. Replaying
// them holds tool choice and query wording constant across both retrievers.
var recordedQueries = map[string]string{
	"codename":                      "release codename",
	"launch / original wording":     "postpone launch",
	"launch / paraphrase":           "release",
	"spare key / paraphrase":        "duplicate front door",
	"reassigned inspection":         "lantern inspection",
	"revised allowance":             "ferry allowance",
	"absent nickname":               "nickname violin",
	"missing detail / related turn": "telescope case colour",
}

func CompareSearch(ctx context.Context, e *inference.Engine, w io.Writer) error {
	db, err := persistence.Open(":memory:")
	if err != nil {
		return err
	}
	defer db.Close()
	state, h, err := memoryFixture(ctx, db)
	if err != nil {
		return err
	}
	hybrid := db.Hybrid(e.Config, provider.NewLocalEmbeddings(e.Config))
	start := time.Now()
	if err := hybrid.Index(ctx, state.Name, state.Version); err != nil {
		return err
	}
	if _, err = fmt.Fprintf(w, "Indexed %d fixture turns with %s in %s. Answer model %s.\n", state.Version, e.Config.Memory.EmbeddingModel, inference.Elapsed(time.Since(start)), e.Config.Local.Model); err != nil {
		return err
	}
	type method struct {
		name                                           string
		reader                                         memory.Reader
		hits, paraphrases, citations, unknown, answers tally
		elapsed                                        time.Duration
	}
	methods := []*method{{name: "keyword", reader: db}, {name: "hybrid", reader: hybrid}}
	for i, row := range memoryCases {
		if row.standalone {
			continue
		}
		query, ok := recordedQueries[row.name]
		if !ok {
			return fmt.Errorf("missing recorded query for %q", row.name)
		}
		args, err := json.Marshal(memory.Arguments{Query: query})
		if err != nil {
			return err
		}
		msgs, _, err := h.Prompt(row.prompt(), "", e.Config.ContextBytes)
		if err != nil {
			return err
		}
		for j := range methods {
			m := methods[(i+j)%2]
			start := time.Now()
			enriched, ids, err := memory.Enrich(ctx, memory.New(m.reader, state.Name, state.Version), string(args), msgs, e.Config.ContextBytes)
			if err != nil {
				return fmt.Errorf("%s lookup: %w", m.name, err)
			}
			lookup := time.Since(start)
			result := e.Run(ctx, enriched, "local", e.Config.Threshold)
			if result.Record.Error != "" {
				return fmt.Errorf("%s answer: %s", m.name, result.Record.Error)
			}

			m.elapsed += lookup
			m.answers.add(row.answerOK(result))
			if row.target != 0 {
				hit := slices.Contains(ids, row.target)
				m.hits.add(hit)
				m.citations.add(row.supportedCitation(result.Answer, ids))
				if strings.Contains(row.name, "paraphrase") {
					m.paraphrases.add(hit)
				}
			} else {
				m.unknown.add(row.answerOK(result))
			}
			if _, err := fmt.Fprintf(w, "%s · %s · query %q · IDs %v · lookup %s · %q\n", row.name, m.name, query, ids, inference.Elapsed(lookup), result.Answer); err != nil {
				return err
			}
		}
	}
	for _, m := range methods {
		if _, err := fmt.Fprintf(w, "%s · hits@3 %s · paraphrases %s · citations %s · UNKNOWN %s · answers %s · mean lookup %s\n", m.name, m.hits, m.paraphrases, m.citations, m.unknown, m.answers, inference.Elapsed(m.elapsed/time.Duration(m.answers.total))); err != nil {
			return err
		}
	}
	return nil
}
