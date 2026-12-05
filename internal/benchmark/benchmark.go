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

func Run(ctx context.Context, e *inference.Engine, rows []Row) (Report, error) {
	var b Report
	for _, row := range rows {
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
	}
	return b, nil
}

func (b Report) String() string {
	return fmt.Sprintf("Rows %d · TP %d · FP %d · TN %d · FN %d\nEscalation precision %s · Recall %s · Local acceptance %s\nAverage latency %s · Estimated cloud cost %s\nLocal inference failures %d · Unanswered %d", b.Stats.Requests, b.TP, b.FP, b.TN, b.FN, inference.Percent(b.TP, b.TP+b.FP), inference.Percent(b.TP, b.TP+b.FN), inference.Percent(b.Stats.Local, b.Stats.Requests), b.Stats.Average(), b.Stats.CostText(), b.LocalFailures, b.Stats.Failures)
}
