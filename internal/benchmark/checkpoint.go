package benchmark

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/microsoft/agent-framework-go/workflow"
	"github.com/microsoft/agent-framework-go/workflow/checkpoint"

	"operator/config"
	"operator/internal/inference"
)

// RunCheckpointed stores aggregate metrics after each completed dataset row.
func RunCheckpointed(ctx context.Context, e *inference.Engine, rows []Row, output io.Writer, dir string) (report Report, err error) {
	// The single-turn routing benchmark has no session memory. Keep earlier
	// routing checkpoints usable when retrieval settings change.
	cfg := e.Config
	cfg.Memory = config.Memory{}
	data, err := json.Marshal(struct {
		Rows   []Row
		Config config.Config
	}{rows, cfg})
	if err != nil {
		return report, err
	}
	id := fmt.Sprintf("routing-v1-%x", sha256.Sum256(data))
	store, err := checkpoint.NewFileSystemJSONStore(dir)
	if err != nil {
		return report, err
	}
	defer func() { err = errors.Join(err, store.Close()) }()
	index, err := store.RetrieveIndex(ctx, id, nil)
	if err != nil {
		return report, err
	}
	var parent *workflow.CheckpointInfo
	if len(index) > 0 {
		parent = &index[len(index)-1]
		raw, err := store.RetrieveCheckpoint(ctx, id, *parent)
		if err != nil {
			return report, err
		}
		if err := json.Unmarshal(raw, &report); err != nil {
			return report, err
		}
		if report.Stats.Requests < 1 || report.Stats.Requests > len(rows) {
			return report, fmt.Errorf("invalid checkpoint row count %d", report.Stats.Requests)
		}
		if _, err := fmt.Fprintf(output, "Restored %d/%d completed rows.\n", report.Stats.Requests, len(rows)); err != nil {
			return report, err
		}
	}
	return runRows(ctx, e, rows, output, report, func(current Report) error {
		raw, err := json.Marshal(current)
		if err != nil {
			return err
		}
		info, err := store.CreateCheckpoint(ctx, id, raw, parent)
		if err == nil {
			parent = &info
		}
		return err
	})
}
