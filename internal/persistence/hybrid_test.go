package persistence

import (
	"context"
	"errors"
	"strings"
	"testing"

	"operator/config"
	"operator/internal/chat"
)

type embedFunc func(context.Context, []string, bool) ([][]float32, error)

func (f embedFunc) Embed(ctx context.Context, batch []string, query bool) ([][]float32, error) {
	return f(ctx, batch, query)
}

func TestHybridSearchScopeCacheAndFallback(t *testing.T) {
	ctx := t.Context()
	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	seed := func(name string, questions ...string) chat.Session {
		state, err := db.OpenSession(ctx, name, 1)
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range questions {
			if err := db.SaveSessionTurn(ctx, state, chat.Turn{User: q, Assistant: "OK"}); err != nil {
				t.Fatal(err)
			}
			state.Version++
		}
		return state
	}
	state := seed("work", "Parcel P-849", "The spare key is in the pot", "A later secret")
	seed("other", "A different secret")
	calls := 0
	fail := false
	embed := embedFunc(func(_ context.Context, batch []string, query bool) ([][]float32, error) {
		if fail {
			return nil, errors.New("offline")
		}
		vectors := make([][]float32, len(batch))
		for i, text := range batch {
			if strings.Contains(text, "secret") {
				t.Fatal("out-of-scope text sent for embedding", text)
			}
			if !query {
				calls++
			}
			if query || strings.Contains(text, "spare key") {
				vectors[i] = []float32{1, 0}
			} else {
				vectors[i] = []float32{0, 1}
			}
		}
		return vectors, nil
	})
	c, err := config.Load("")
	if err != nil {
		t.Fatal(err)
	}
	hybrid := db.Hybrid(c, embed)
	for range 2 {
		got, err := hybrid.SearchTurns(ctx, "work", 2, "P-849")
		if err != nil || len(got) != 2 || got[0].ID != 1 || got[1].ID != 2 {
			t.Fatal(got, err)
		}
	}
	if calls != 2 {
		t.Fatalf("indexed %d texts, want 2", calls)
	}
	c.Memory.EmbeddingModel = "another"
	if err := db.Hybrid(c, embed).Index(ctx, "work", 2); err != nil || calls != 4 {
		t.Fatal(calls, err)
	}
	fail = true
	if _, err := hybrid.SearchTurns(ctx, "work", 2, "parcel"); !errors.Is(err, errEmbedding) {
		t.Fatal(err)
	}
	var fallback bool
	hybrid.OnUnavailable = func() { fallback = true }
	got, err := hybrid.SearchTurns(ctx, "work", 2, "parcel")
	if err != nil || !fallback || len(got) != 1 || got[0].ID != 1 {
		t.Fatal(got, err)
	}
	if err := db.ClearSession(ctx, state); err != nil {
		t.Fatal(err)
	}
	// Simulate delayed embedding writes from before the clear.
	if err := hybrid.cache(ctx, state.Name, []int64{1}, [][]float32{{1, 0}}); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.db.QueryRow("SELECT count(*) FROM turn_embeddings").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

func TestHybridRejectsInvalidVectors(t *testing.T) {
	for _, vectors := range [][][]float32{nil, {{0, 0}}, {nil}} {
		h := &HybridStore{embedder: embedFunc(func(context.Context, []string, bool) ([][]float32, error) { return vectors, nil })}
		if _, err := h.vectors(t.Context(), []string{"text"}, true); !errors.Is(err, errEmbedding) {
			t.Fatal(vectors, err)
		}
	}
}
