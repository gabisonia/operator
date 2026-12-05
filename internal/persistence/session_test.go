package persistence

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
)

func TestSummaryBackfillsExistingDatabaseAndAdaptsToWindow(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = old.Exec(`
		CREATE TABLE sessions (name TEXT PRIMARY KEY, version INTEGER NOT NULL DEFAULT 0, note TEXT NOT NULL DEFAULT '');
		CREATE TABLE session_turns (session TEXT NOT NULL, version INTEGER NOT NULL, question TEXT NOT NULL, answer TEXT NOT NULL, PRIMARY KEY(session,version));
		INSERT INTO sessions VALUES ('work', 7, 'a prior note');
		INSERT INTO session_turns VALUES ('work', 1, 'first', 'one'), ('work', 4, 'second', 'two'), ('work', 7, 'third', 'three');`)
	if err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := t.Context()
	for _, limit := range []int{1, 1, 2, 3} {
		s, err := db.OpenSession(ctx, "work", limit)
		if err != nil || len(s.Turns) != limit*2 || s.Summary.Turns != 3-limit || s.Version != 7 || s.Note != "a prior note" {
			t.Fatal(limit, s, err)
		}
		if strings.Count(s.Summary.Text, "User: first") != min(1, 3-limit) || strings.Contains(s.Summary.Text, s.Turns[0].Content) {
			t.Fatal(s)
		}
	}
	s, err := db.OpenSession(ctx, "work", 1)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.ClearSession(ctx, s); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.db.QueryRow("SELECT count(*) FROM session_summaries").Scan(&n); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}
