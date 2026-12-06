// Package benchmark runs independently labeled single-turn examples through the live router.
package benchmark

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"operator/internal/chat"
	"operator/internal/inference"
)

type Row struct {
	Prompt   string `json:"prompt"`
	Expected *bool  `json:"expected_escalation"`
}

func Read(input io.Reader) ([]Row, error) {
	s := bufio.NewScanner(input)
	s.Buffer(make([]byte, 4096), 1<<20)
	var rows []Row
	for line := 1; s.Scan(); line++ {
		if len(bytes.TrimSpace(s.Bytes())) == 0 {
			continue
		}
		var r Row
		if err := json.Unmarshal(s.Bytes(), &r); err != nil {
			return nil, fmt.Errorf("line %d: %w", line, err)
		}
		if strings.TrimSpace(r.Prompt) == "" || r.Expected == nil {
			return nil, fmt.Errorf("line %d needs prompt and expected_escalation", line)
		}
		rows = append(rows, r)
	}
	if err := s.Err(); err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, fmt.Errorf("empty dataset")
	}
	return rows, nil
}

type Report struct {
	Stats                         inference.Stats
	TP, FP, TN, FN, LocalFailures int
}

func Run(ctx context.Context, e *inference.Engine, rows []Row, output io.Writer) (Report, error) {
	return runRows(ctx, e, rows, output, Report{}, nil)
}

func runRows(ctx context.Context, e *inference.Engine, rows []Row, output io.Writer, b Report, save func(Report) error) (Report, error) {
	for i := b.Stats.Requests; i < len(rows); i++ {
		row := rows[i]
		if err := ctx.Err(); err != nil {
			return b, err
		}
		result := e.Run(ctx, []chat.Message{{Role: "user", Content: row.Prompt}}, "auto", e.Config.Threshold)
		r := result.Record
		if err := ctx.Err(); err != nil {
			return b, err
		}
		b.Stats.Add(r)
		if r.Evaluation == nil {
			b.LocalFailures++
		}
		pos := r.Route == "escalate"
		switch {
		case pos && *row.Expected:
			b.TP++
		case pos:
			b.FP++
		case *row.Expected:
			b.FN++
		default:
			b.TN++
		}
		if save != nil {
			if err := save(b); err != nil {
				return b, err
			}
		}
		expected := "local"
		if *row.Expected {
			expected = "escalate"
		}
		if _, err := fmt.Fprintf(output, "[%d/%d] %q\n  Expected %s · Routed %s · %s\n  Answer: %s · Total: %s\n",
			i+1, len(rows), row.Prompt, expected, r.Route, r.Reason, r.AnswerSource(), inference.Elapsed(r.Total)); err != nil {
			return b, err
		}
		if r.Error != "" {
			if _, err := fmt.Fprintf(output, "  Error: %q\n", r.Error); err != nil {
				return b, err
			}
		}
	}
	return b, nil
}

func (b Report) String() string {
	return fmt.Sprintf("\nBenchmark summary · %d requests\nAnswered locally %d · Answered by cloud %d · Unanswered %d\nEscalation precision %s · Recall %s · Local acceptance %s\nExpected escalations caught %d · Missed %d · Extra escalations %d · Expected local accepts %d\nAverage latency %s · Estimated cloud cost %s\nLocal inference failures %d", b.Stats.Requests, b.Stats.Local, b.Stats.Cloud, b.Stats.Failures, inference.Percent(b.TP, b.TP+b.FP), inference.Percent(b.TP, b.TP+b.FN), inference.Percent(b.Stats.Local, b.Stats.Requests), b.TP, b.FN, b.FP, b.TN, b.Stats.Average(), b.Stats.CostText(), b.LocalFailures)
}
