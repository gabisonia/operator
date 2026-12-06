// Package persistence stores inference records and explicitly named chat sessions.
package persistence

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"

	"operator/internal/inference"
)

type Store struct{ db *sql.DB }

func Open(path string) (*Store, error) {
	if path == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			return nil, err
		}
		path = filepath.Join(dir, "operator", "history.sqlite3")
	}
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return nil, err
		}
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err = db.Exec("PRAGMA busy_timeout=5000"); err == nil {
		_, err = db.Exec("CREATE TABLE IF NOT EXISTS inference (id INTEGER PRIMARY KEY, metadata TEXT NOT NULL)")
	}
	if err == nil {
		_, err = db.Exec("CREATE TABLE IF NOT EXISTS sessions (name TEXT PRIMARY KEY, version INTEGER NOT NULL DEFAULT 0, note TEXT NOT NULL DEFAULT '')")
	}
	if err == nil {
		_, err = db.Exec(`CREATE TABLE IF NOT EXISTS session_turns (
            session TEXT NOT NULL, version INTEGER NOT NULL, question TEXT NOT NULL, answer TEXT NOT NULL,
            PRIMARY KEY(session, version))`)
	}
	if err == nil {
		_, err = db.Exec(`CREATE TABLE IF NOT EXISTS session_summaries (
			session TEXT PRIMARY KEY, through_version INTEGER NOT NULL, turns INTEGER NOT NULL, summary TEXT NOT NULL)`)
	}
	if err == nil {
		_, err = db.Exec(`CREATE TABLE IF NOT EXISTS turn_embeddings (
   session TEXT NOT NULL, version INTEGER NOT NULL, space TEXT NOT NULL, vector BLOB NOT NULL,
   PRIMARY KEY(session,space,version))`)
	}
	if err != nil {
		db.Close()
		return nil, err
	}
	return &Store{db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) Save(ctx context.Context, r inference.Record) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, "INSERT INTO inference(metadata) VALUES (?)", string(data))
	return err
}

func (s *Store) Recent(ctx context.Context, n int) ([]inference.Record, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT metadata FROM inference ORDER BY id DESC LIMIT ?", n)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []inference.Record
	for rows.Next() {
		var data []byte
		var r inference.Record
		if err = rows.Scan(&data); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(data, &r); err != nil {
			return nil, err
		}
		result = append(result, r)
	}
	return result, rows.Err()
}
