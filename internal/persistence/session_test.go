package persistence

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"operator/internal/chat"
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

func TestMemoryToolSearchSnapshot(t *testing.T) {
	db, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := t.Context()
	s, err := db.OpenSession(ctx, "work", 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"Launch delayed by heavy rain.", "Launch rescheduled after hail."} {
		if err := db.SaveSessionTurn(ctx, s, chat.Turn{User: text, Assistant: "OK"}); err != nil {
			t.Fatal(err)
		}
		s.Version++
	}
	hits, err := db.SearchTurns(ctx, "work", 1, "launch")
	if err != nil || len(hits) != 1 || hits[0].ID != 1 {
		t.Fatal(hits, err)
	}
	hits, err = db.SearchTurns(ctx, "work", 1, "launch "+strings.Repeat("extra ", 30))
	if err != nil || len(hits) != 1 || hits[0].ID != 1 {
		t.Fatal(hits, err)
	}
	hits, err = db.SearchTurns(ctx, "work", 2, "launch rain")
	if err != nil || len(hits) != 2 || hits[0].ID != 1 {
		t.Fatal(hits, err)
	}
	if err := db.ClearSession(ctx, s); err != nil {
		t.Fatal(err)
	}
	hits, err = db.SearchTurns(ctx, "work", 2, "launch")
	if err != nil || len(hits) != 0 {
		t.Fatal(hits, err)
	}
}
