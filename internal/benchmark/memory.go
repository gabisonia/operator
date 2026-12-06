package benchmark

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"operator/internal/chat"
	"operator/internal/inference"
	"operator/internal/memory"
	"operator/internal/persistence"
)

// RunMemory exercises the live local provider and real SQLite search. Every
// case reads the same isolated snapshot; answers cannot leak into later cases.
func RunMemory(ctx context.Context, e *inference.Engine, w io.Writer) error {
	db, err := persistence.Open(":memory:")
	if err != nil {
		return err
	}
	defer db.Close()
	state, h, err := memoryFixture(ctx, db)
	if err != nil {
		return err
	}
	var choices, hits, citations, offAnswers, onAnswers, latest, abstentions tally
	var failures int
	out := bufio.NewWriter(w)
	var delta time.Duration
	for i, row := range memoryCases {
		msgs, _, err := h.Prompt(row.prompt(), "", e.Config.ContextBytes)
		if err != nil {
			return err
		}
		var off inference.Result
		baseline := func() { off = e.Run(ctx, msgs, "local", e.Config.Threshold) }
		if i%2 == 0 {
			baseline()
		}
		reader := queryRecorder{Reader: db}
		on := e.RunWithMemory(ctx, msgs, "local", e.Config.Threshold, memory.New(&reader, state.Name, state.Version))
		if i%2 == 1 {
			baseline()
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		t := on.Record.Tool
		used := t.Status == "searched"
		choiceOK := used == !row.standalone && (used || t.Status == "skipped")
		choices.add(choiceOK)
		offOK, onOK := row.answerOK(off), row.answerOK(on)
		offAnswers.add(offOK)
		onAnswers.add(onOK)
		if row.obsolete != nil {
			latest.add(onOK)
		}
		if row.target == 0 && !row.standalone {
			abstentions.add(onOK)
		}
		d := on.Record.Total - off.Record.Total
		delta += d
		fmt.Fprintf(out, "%s · %s\n  Tool %s · keywords %q · IDs %v · lookup %s · choice correct %t\n", row.name, on.Record.AnswerSource(), t.Status, reader.query, t.TurnIDs, inference.Elapsed(t.Lookup), choiceOK)
		if row.target != 0 {
			hit := slices.Contains(t.TurnIDs, row.target)
			cited := row.citationOK(on)
			hits.add(hit)
			citations.add(cited)
			fmt.Fprintf(out, "  Expected turn %d · retrieved %t · citation correct %t\n", row.target, hit, cited)
		}
		fmt.Fprintf(out, "  Baseline %s · correct %t · %q\n  Enabled  %s · correct %t · %q\n  Paired delta %s\n", inference.Elapsed(off.Record.Total), offOK, off.Answer, inference.Elapsed(on.Record.Total), onOK, on.Answer, inference.Elapsed(d))
		if off.Record.Error != "" || on.Record.Error != "" {
			failures++
			fmt.Fprintf(out, "  Provider error · baseline %q · enabled %q\n", off.Record.Error, on.Record.Error)
		}
		if err := out.Flush(); err != nil {
			return err
		}
	}
	n := len(memoryCases)
	fmt.Fprintf(out, "Tool choices %s · source hits@3 %s · supported citations %s\n", choices, hits, citations)
	fmt.Fprintf(out, "Answers · baseline %s · enabled %s · latest decisions %s · abstentions %s\n", offAnswers, onAnswers, latest, abstentions)
	fmt.Fprintf(out, "Mean paired latency delta %s · local-only\n", inference.Elapsed(delta/time.Duration(n)))
	if err := out.Flush(); err != nil {
		return err
	}
	if failures > 0 {
		return fmt.Errorf("%d memory benchmark cases had inference failures", failures)
	}
	return nil
}

// Record model-generated keywords only for the synthetic benchmark.
type queryRecorder struct {
	memory.Reader
	query string
}

func (r *queryRecorder) SearchTurns(ctx context.Context, name string, version int64, q string) ([]memory.Match, error) {
	r.query = q
	return r.Reader.SearchTurns(ctx, name, version, q)
}

type tally struct{ passed, total int }

func (t *tally) add(ok bool) {
	t.total++
	if ok {
		t.passed++
	}
}

func (t tally) String() string { return fmt.Sprintf("%d/%d", t.passed, t.total) }

func memoryFixture(ctx context.Context, db *persistence.Store) (chat.Session, *chat.History, error) {
	state, err := db.OpenSession(ctx, "fixture", 1)
	if err != nil {
		return chat.Session{}, nil, err
	}
	save := func(q, a string) error {
		if err := db.SaveSessionTurn(ctx, state, chat.Turn{User: q, Assistant: a}); err != nil {
			return err
		}
		state.Version++
		return nil
	}
	for _, fact := range memoryFacts {
		if err := save(fact, "Understood."); err != nil {
			return chat.Session{}, nil, err
		}
	}
	filler := chat.NewHistory(1)
	for i := 1; i <= 24; i++ {
		q := fmt.Sprintf("Inventory entry %02d. ", i) + strings.Repeat("Count the brass washers in this drawer. ", 3)
		const reply = "There are four washers."
		filler.Commit(q, reply)
		if err := save(q, reply); err != nil {
			return chat.Session{}, nil, err
		}
	}
	state, err = db.OpenSession(ctx, state.Name, 1)
	if err != nil {
		return chat.Session{}, nil, err
	}
	h := chat.NewHistory(1)
	h.Restore(state.Turns, state.Summary)
	// Compare with a filler-only history so even partial source excerpts
	// leaking into the raw window or summary invalidate the experiment.
	if !slices.Equal(h.Messages(), filler.Messages()) || h.Summary().Text != filler.Summary().Text {
		return chat.Session{}, nil, fmt.Errorf("fixture leaked source material into the prompt")
	}
	return state, h, nil
}
