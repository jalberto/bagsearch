// Package search is mathom's own search over a folder of Markdown notes:
// keyword search with SQLite FTS5, in one SQLite file per bag. The file is
// derived: delete it and the next Sync builds it again from the notes.
package search

import (
	"database/sql"
	"fmt"

	_ "modernc.org/sqlite"
)

// version names the layout of the index. A file with another version is
// emptied and built again.
const version = "1"

// Index is one bag's search index.
type Index struct {
	db   *sql.DB
	Root string
}

const schema = `
CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS docs (
	id INTEGER PRIMARY KEY, path TEXT UNIQUE NOT NULL, title TEXT NOT NULL, hash TEXT NOT NULL);
CREATE VIRTUAL TABLE IF NOT EXISTS docs_fts USING fts5(title, body, tokenize='porter unicode61');
`

// Open opens or creates the index at dbPath for the notes under root.
func Open(dbPath, root string) (*Index, error) {
	db, err := sql.Open("sqlite", dbPath+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("schema: %w", err)
	}
	var have string
	db.QueryRow(`SELECT value FROM meta WHERE key='version'`).Scan(&have)
	if have != version {
		if _, err := db.Exec(`DELETE FROM docs; DELETE FROM docs_fts; INSERT OR REPLACE INTO meta VALUES ('version', ?)`, version); err != nil {
			db.Close()
			return nil, err
		}
	}
	return &Index{db: db, Root: root}, nil
}

func (ix *Index) Close() error { return ix.db.Close() }
