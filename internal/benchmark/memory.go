package benchmark

import (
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
	state, err := db.OpenSession(ctx, "fixture", 1)
	if err != nil {
		return err
	}
	save := func(q, a string) error {
		if err := db.SaveSessionTurn(ctx, state, chat.Turn{User: q, Assistant: a}); err != nil {
			return err
		}
		state.Version++
		return nil
	}
	if err := save("The release codename is Juniper-47.", "Understood."); err != nil {
		return err
	}
	for i := 1; i <= 24; i++ {
		q := fmt.Sprintf("Inventory entry %02d. ", i) + strings.Repeat("Count the brass washers in this drawer. ", 3)
		if err := save(q, "There are four washers."); err != nil {
			return err
		}
	}
	state, err = db.OpenSession(ctx, state.Name, 1)
	if err != nil {
		return err
	}
	h := chat.NewHistory(1)
	h.Restore(state.Turns, state.Summary)
	rows := []struct {
		name, query, answer string
		search              bool
	}{
		{"older fact", "What release codename did I give you earlier? Reply with the codename and cite the saved turn.", "juniper-47", true},
		{"absent fact", "What nickname did I previously give my telescope? If our conversation does not say, reply UNKNOWN.", "unknown", true},
		{"standalone", "What is six times seven? Reply with the number only.", "42", false},
	}
	var choices, answers, failures int
	var delta time.Duration
	for i, row := range rows {
		msgs, _, err := h.Prompt(row.query, "", e.Config.ContextBytes)
		if err != nil {
			return err
		}
		for _, m := range msgs {
			if strings.Contains(strings.ToLower(m.Content), "juniper-47") {
				return fmt.Errorf("fixture leaked older fact into prompt")
			}
		}
		var off, on inference.Result
		baseline := func() { off = e.Run(ctx, msgs, "local", e.Config.Threshold) }
		if i%2 == 0 {
			baseline()
		}
		on = e.RunWithMemory(ctx, msgs, "local", e.Config.Threshold, memory.New(db, state.Name, state.Version))
		if i%2 == 1 {
			baseline()
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		t := on.Record.Tool
		used := t != nil && t.Status == "searched"
		choiceOK := used == row.search && t != nil && (t.Status == "searched" || t.Status == "skipped")
		if choiceOK {
			choices++
		}
		answer := strings.ToLower(strings.TrimSpace(on.Answer))
		correct := strings.Trim(answer, " .*!\n") == row.answer
		if i == 0 {
			correct = strings.Contains(answer, row.answer) && t != nil && slices.Contains(t.TurnIDs, int64(1))
		}
		if correct {
			answers++
		}
		d := on.Record.Total - off.Record.Total
		delta += d
		fmt.Fprintf(w, "%s · %s\n  Tool %s · turn IDs %v · lookup %s · choice correct %t · answer correct %t\n  Baseline %s · enabled %s · delta %s\n  Answer %q\n", row.name, on.Record.AnswerSource(), t.Status, t.TurnIDs, inference.Elapsed(t.Lookup), choiceOK, correct, inference.Elapsed(off.Record.Total), inference.Elapsed(on.Record.Total), inference.Elapsed(d), on.Answer)
		if off.Record.Error != "" || on.Record.Error != "" {
			failures++
			fmt.Fprintf(w, "  Provider error · baseline %q · enabled %q\n", off.Record.Error, on.Record.Error)
		}
	}
	fmt.Fprintf(w, "Tool choices %d/%d · answer checks %d/%d · mean paired latency delta %s · local-only\n", choices, len(rows), answers, len(rows), inference.Elapsed(delta/time.Duration(len(rows))))
	if failures > 0 {
		return fmt.Errorf("%d memory benchmark cases had inference failures", failures)
	}
	return nil
}
