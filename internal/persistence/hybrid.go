package persistence

import (
	"cmp"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"slices"

	"operator/config"
	"operator/internal/memory"
)

// Embedder returns one vector per input in input order.
type Embedder interface {
	Embed(context.Context, []string, bool) ([][]float32, error)
}

type HybridStore struct {
	*Store
	space    string
	embedder Embedder
	// OnUnavailable enables keyword fallback in chat. Benchmarks leave it nil
	// so a provider failure cannot be mistaken for a hybrid measurement.
	OnUnavailable func()
}

func (s *Store) Hybrid(c config.Config, embedder Embedder) *HybridStore {
	return &HybridStore{Store: s, space: "v1:" + c.Local.Endpoint + " " + c.Memory.EmbeddingModel, embedder: embedder}
}

var errEmbedding = errors.New("local embeddings unavailable")

func (s *HybridStore) vectors(ctx context.Context, texts []string, query bool) ([][]float32, error) {
	vectors, err := s.embedder.Embed(ctx, texts, query)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", errEmbedding, err)
	}
	if len(vectors) != len(texts) {
		return nil, fmt.Errorf("%w: wrong vector count", errEmbedding)
	}
	for _, v := range vectors {
		norm := 0.0
		for _, x := range v {
			norm += float64(x) * float64(x)
		}
		if norm == 0 || math.IsNaN(norm) || math.IsInf(norm, 0) {
			return nil, fmt.Errorf("%w: invalid vector", errEmbedding)
		}
	}
	return vectors, nil
}

// Index builds missing vectors lazily, including turns saved before hybrid
// search was enabled. No database lock is held during provider calls.
func (s *HybridStore) Index(ctx context.Context, name string, version int64) error {
	for {
		rows, err := s.db.QueryContext(ctx, `SELECT t.version,substr(t.question,1,512),substr(t.answer,1,512)
   FROM session_turns t LEFT JOIN turn_embeddings e ON e.session=t.session AND e.version=t.version AND e.space=?
   WHERE t.session=? AND t.version<=? AND e.version IS NULL ORDER BY t.version LIMIT 16`, s.space, name, version)
		if err != nil {
			return err
		}
		var ids []int64
		var texts []string
		for rows.Next() {
			var id int64
			var q, a string
			if err := rows.Scan(&id, &q, &a); err != nil {
				rows.Close()
				return err
			}
			ids = append(ids, id)
			texts = append(texts, q+"\n"+a)
		}
		err = rows.Err()
		rows.Close()
		if err != nil || len(ids) == 0 {
			return err
		}
		vectors, err := s.vectors(ctx, texts, false)
		if err != nil {
			return err
		}
		if err := s.cache(ctx, name, ids, vectors); err != nil {
			return err
		}
	}
}

func (s *HybridStore) cache(ctx context.Context, name string, ids []int64, vectors [][]float32) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for i, v := range vectors {
		data := make([]byte, 0, len(v)*4)
		for _, x := range v {
			data = binary.LittleEndian.AppendUint32(data, math.Float32bits(x))
		}
		// A concurrent clear may have deleted this turn while Ollama was running.
		_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO turn_embeddings(session,version,space,vector)
   SELECT session,version,?,? FROM session_turns WHERE session=? AND version=?`, s.space, data, name, ids[i])
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *HybridStore) SearchTurns(ctx context.Context, name string, version int64, query string) ([]memory.Match, error) {
	words, err := s.Store.SearchTurns(ctx, name, version, query)
	if err != nil {
		return nil, err
	}
	similar, err := s.semantic(ctx, name, version, query)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if s.OnUnavailable != nil && errors.Is(err, errEmbedding) {
			s.OnUnavailable()
			return words, nil
		}
		return nil, err
	}
	// Interleave ranked lists. The strongest literal hit retains the first slot
	// and keeps its term-centered excerpt when the same turn appears twice.
	var out []memory.Match
	seen := map[int64]bool{}
	for i := 0; i < max(len(words), len(similar)); i++ {
		for _, list := range [][]memory.Match{words, similar} {
			if i < len(list) && !seen[list[i].ID] {
				out = append(out, list[i])
				seen[list[i].ID] = true
				if len(out) == 3 {
					return out, nil
				}
			}
		}
	}
	return out, nil
}

func (s *HybridStore) semantic(ctx context.Context, name string, version int64, query string) ([]memory.Match, error) {
	if err := s.Index(ctx, name, version); err != nil {
		return nil, err
	}
	vectors, err := s.vectors(ctx, []string{query}, true)
	if err != nil {
		return nil, err
	}
	q := vectors[0]
	var queryNorm float64
	for _, x := range q {
		queryNorm += float64(x) * float64(x)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT t.version,substr(t.question,1,260),substr(t.answer,1,260),e.vector
  FROM session_turns t JOIN turn_embeddings e ON e.session=t.session AND e.version=t.version
  WHERE t.session=? AND t.version<=? AND e.space=?`, name, version, s.space)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type scored struct {
		match memory.Match
		score float64
	}
	var best []scored
	for rows.Next() {
		var hit scored
		var raw []byte
		if err := rows.Scan(&hit.match.ID, &hit.match.User, &hit.match.Assistant, &raw); err != nil {
			return nil, err
		}
		if len(raw) != 4*len(q) {
			return nil, fmt.Errorf("%w: cached vector dimension mismatch", errEmbedding)
		}
		var dot, dn float64
		for i, x := range q {
			y := float64(math.Float32frombits(binary.LittleEndian.Uint32(raw[4*i:])))
			dot += float64(x) * y
			dn += y * y
		}
		hit.score = dot / math.Sqrt(queryNorm*dn)
		const minCosine = 0.5
		if hit.score < minCosine || math.IsNaN(hit.score) {
			continue
		}
		best = append(best, hit)
		slices.SortFunc(best, func(a, b scored) int {
			if c := cmp.Compare(b.score, a.score); c != 0 {
				return c
			}
			return cmp.Compare(b.match.ID, a.match.ID)
		})
		best = best[:min(3, len(best))]
	}
	var matches []memory.Match
	for _, x := range best {
		matches = append(matches, x.match)
	}
	return matches, rows.Err()
}
