package persistence

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"
	"unicode"

	"operator/internal/chat"
	"operator/internal/memory"
)

var errSessionChanged = errors.New("session changed in another terminal; reopen it with /session NAME")

func (s *Store) OpenSession(ctx context.Context, name string, limit int) (state chat.Session, err error) {
	state.Name = name
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return state, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, "INSERT INTO sessions(name) VALUES (?) ON CONFLICT(name) DO NOTHING", name); err != nil {
		return state, err
	}
	if err = tx.QueryRowContext(ctx, "SELECT version,note FROM sessions WHERE name=?", name).Scan(&state.Version, &state.Note); err != nil {
		return state, err
	}
	if limit == 0 {
		return state, tx.Commit()
	}
	if err := loadSummary(ctx, tx, &state, limit); err != nil {
		return state, err
	}
	rows, err := tx.QueryContext(ctx, "SELECT question,answer FROM session_turns WHERE session=? ORDER BY version DESC LIMIT ?", name, limit)
	if err != nil {
		return state, err
	}
	turns, err := readTurns(rows)
	if err != nil {
		return state, err
	}
	slices.Reverse(turns)
	for _, turn := range turns {
		state.Turns = append(state.Turns, chat.Message{Role: "user", Content: turn.User}, chat.Message{Role: "assistant", Content: turn.Assistant})
	}
	return state, tx.Commit()
}

// Cache the evicted prefix in the same snapshot as the recent transcript.
// Session versions may have gaps from note edits and clears.
func loadSummary(ctx context.Context, tx *sql.Tx, state *chat.Session, limit int) error {
	var cutoff int64
	err := tx.QueryRowContext(ctx, "SELECT version FROM session_turns WHERE session=? ORDER BY version DESC LIMIT 1 OFFSET ?", state.Name, limit).Scan(&cutoff)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}

	var through int64
	err = tx.QueryRowContext(ctx, "SELECT through_version,turns,summary FROM session_summaries WHERE session=? AND through_version<=?", state.Name, cutoff).
		Scan(&through, &state.Summary.Turns, &state.Summary.Text)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if through == cutoff {
		return nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT question,answer FROM session_turns
		WHERE session=? AND version>? AND version<=? ORDER BY version`, state.Name, through, cutoff)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var question, answer string
		if err := rows.Scan(&question, &answer); err != nil {
			return err
		}
		state.Summary.Add(question, answer)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO session_summaries(session,through_version,turns,summary) VALUES (?,?,?,?)
		ON CONFLICT(session) DO UPDATE SET through_version=excluded.through_version,turns=excluded.turns,summary=excluded.summary`,
		state.Name, cutoff, state.Summary.Turns, state.Summary.Text)
	return err
}

func readTurns(rows *sql.Rows) ([]chat.Turn, error) {
	defer rows.Close()
	var turns []chat.Turn
	for rows.Next() {
		var t chat.Turn
		if err := rows.Scan(&t.User, &t.Assistant); err != nil {
			return nil, err
		}
		turns = append(turns, t)
	}
	return turns, rows.Err()
}

// A single version covers notes, accepted turns and clears. A reply prepared
// against an old version cannot resurrect a cleared conversation.
func (s *Store) changeSession(ctx context.Context, state chat.Session, note string, change func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, "UPDATE sessions SET version=version+1,note=? WHERE name=? AND version=?", note, state.Name, state.Version)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errSessionChanged
	}
	if change != nil {
		if err := change(tx); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) SaveSessionTurn(ctx context.Context, state chat.Session, t chat.Turn) error {
	return s.changeSession(ctx, state, state.Note, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, "INSERT INTO session_turns(session,version,question,answer) VALUES (?,?,?,?)", state.Name, state.Version+1, t.User, t.Assistant)
		return err
	})
}

func (s *Store) SetSessionNote(ctx context.Context, state chat.Session, note string) error {
	return s.changeSession(ctx, state, note, nil)
}

func (s *Store) ClearSession(ctx context.Context, state chat.Session) error {
	return s.changeSession(ctx, state, "", func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, "DELETE FROM turn_embeddings WHERE session=?", state.Name); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "DELETE FROM session_summaries WHERE session=?", state.Name); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, "DELETE FROM session_turns WHERE session=?", state.Name)
		return err
	})
}

func (s *Store) Recall(ctx context.Context, name, term string) ([]chat.Turn, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT substr(question,1,500),substr(answer,1,500) FROM session_turns
        WHERE session=? AND (instr(lower(question),lower(?))>0 OR instr(lower(answer),lower(?))>0)
        ORDER BY version DESC LIMIT 5`, name, term, term)
	if err != nil {
		return nil, err
	}
	return readTurns(rows)
}

func (s *Store) Sessions(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT name FROM sessions ORDER BY name")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

// SearchTurns ranks exchanges by the number of matching distinct terms, then
// recency. Excerpts start near a hit even when the source message is long.
func (s *Store) SearchTurns(ctx context.Context, name string, version int64, query string) ([]memory.Match, error) {
	terms := strings.FieldsFunc(strings.ToLower(query), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	if len(terms) == 0 {
		return nil, nil
	}
	// Bound the SQL work for full questions. The hybrid embedder still sees
	// the original text, including words beyond this lexical window.
	terms = terms[:min(len(terms), 16)]
	values := strings.TrimSuffix(strings.Repeat("(?),", len(terms)), ",")
	args := make([]any, 0, len(terms)+2)
	for _, term := range terms {
		args = append(args, term)
	}
	args = append(args, name, version)
	rows, err := s.db.QueryContext(ctx, `WITH terms(word) AS (VALUES `+values+`),
		hits AS (SELECT version,question,answer,word,instr(lower(question),word) AS q,instr(lower(answer),word) AS a
			FROM session_turns CROSS JOIN terms WHERE session=? AND version<=?)
		SELECT version,substr(question,max(1,coalesce(min(nullif(q,0)),1)-80),260),
			substr(answer,max(1,coalesce(min(nullif(a,0)),1)-80),260)
		FROM hits WHERE q>0 OR a>0 GROUP BY version ORDER BY count(DISTINCT word) DESC,version DESC LIMIT 3`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	matches := []memory.Match{}
	for rows.Next() {
		var m memory.Match
		if err := rows.Scan(&m.ID, &m.User, &m.Assistant); err != nil {
			return nil, err
		}
		matches = append(matches, m)
	}
	return matches, rows.Err()
}
