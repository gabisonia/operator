package persistence

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"operator/internal/chat"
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
