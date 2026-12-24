// Package search finds notes in a folder of Markdown files: keyword search
// with SQLite FTS5, semantic search with a small GGUF embedding model run by
// llama.cpp, and the two merged by score. It keeps one SQLite
// file per folder. The file is derived: delete it and the next Sync builds it
// again from the notes.
package search

import (
	"database/sql"
	"encoding/binary"
	"fmt"
	"math"
	"sync"

	_ "modernc.org/sqlite"
)

// version names the layout of the index. A file with another version is
// emptied and built again.
const version = "6"

const chunkerVersion = "c4"

// sectionBits is the part of a docs_fts rowid that numbers the section; the
// rest is the note's id, so a note's rows are one range. A note of
// maxNoteBytes cannot hold 1<<24 sections.
const sectionBits = 24

// Index is one bag's search index.
type Index struct {
	db   *sql.DB
	Root string
	Cfg  *Config // nil: keyword search only
	lock string  // held while a sync embeds, so two syncs do not embed the same notes

	// FieldTypes says which frontmatter keys are numbers, by key: "number".
	// A key not named compares as text. The caller reads it from the bag's schemas.
	FieldTypes map[string]string

	Rank *Rank // nil: hybrid and semantic hits keep the order their scores give

	// Folder, when set, keeps every search and list to the notes under this
	// folder of Root, such as "projects/x". It is applied before any limit.
	Folder string

	Exclude []string // .gitignore patterns, from Root, of notes that Sync leaves out
	Tracked bool     // Sync takes only the notes that git tracks, and fails outside a repo

	embOnce sync.Once
	emb     *Embedder
	embErr  error
}

const schema = `
CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS docs (
	id INTEGER PRIMARY KEY, path TEXT UNIQUE NOT NULL, title TEXT NOT NULL, hash TEXT NOT NULL,
	embedded INTEGER NOT NULL DEFAULT 0);
CREATE VIRTUAL TABLE IF NOT EXISTS docs_fts USING fts5(title, body, ids, tokenize='porter unicode61');
CREATE TABLE IF NOT EXISTS chunks (
	doc_id INTEGER NOT NULL, seq INTEGER NOT NULL, vec BLOB NOT NULL,
	heading TEXT NOT NULL DEFAULT '', from_line INTEGER NOT NULL DEFAULT 0, to_line INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (doc_id, seq));
CREATE TABLE IF NOT EXISTS fields (doc_id INTEGER NOT NULL, key TEXT NOT NULL, value TEXT NOT NULL, num REAL);
CREATE INDEX IF NOT EXISTS fields_key ON fields(key, value);
CREATE INDEX IF NOT EXISTS fields_doc ON fields(doc_id);
`

// Open opens or creates the index at dbPath for the notes under root. Set
// Cfg before Sync or Search to use a model.
func Open(dbPath, root string) (*Index, error) {
	db, err := sql.Open("sqlite", dbPath+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(120000)&_txlock=immediate")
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
		// The chunks and docs_fts tables are dropped, not emptied: a new version may change their columns.
		if _, err := db.Exec(`DELETE FROM docs; DROP TABLE docs_fts; DROP TABLE chunks; DELETE FROM fields; INSERT OR REPLACE INTO meta VALUES ('version', ?)`, version); err != nil {
			db.Close()
			return nil, err
		}
		if _, err := db.Exec(schema); err != nil {
			db.Close()
			return nil, fmt.Errorf("schema: %w", err)
		}
	}
	return &Index{db: db, Root: root, lock: dbPath + ".lock"}, nil
}

// embedder loads the model the first time it is needed, on the device the
// work calls for: a search is one chunk, a sync all the pending ones.
func (ix *Index) embedder(work int) (*Embedder, error) {
	ix.embOnce.Do(func() {
		cfg := *ix.Cfg
		if work == 1 && cfg.Workers == 0 {
			cfg.Workers = 1 // one query fills one context; the others only hold memory
		}
		ix.emb, ix.embErr = NewEmbedder(cfg, cfg.Choose(work))
	})
	return ix.emb, ix.embErr
}

func (ix *Index) Close() error {
	if ix.emb != nil {
		ix.emb.Close()
	}
	return ix.db.Close()
}

func countTokens(e *Embedder, s string) int {
	if s == "" {
		return 0
	}
	return e.CountTokens(s)
}

// encode stores a vector as a scale and one signed byte per dimension: a
// quarter of the size of float32, and no question of the test sets lost its note.
func encode(v []float32) []byte {
	var top float32
	for _, x := range v {
		top = max(top, x, -x)
	}
	if top == 0 {
		top = 1
	}
	b := make([]byte, 4+len(v))
	binary.LittleEndian.PutUint32(b, math.Float32bits(top/127))
	for i, x := range v {
		b[4+i] = byte(int8(math.Round(float64(x / top * 127))))
	}
	return b
}

func scale(b []byte) float32 { return math.Float32frombits(binary.LittleEndian.Uint32(b)) }

func decode(b []byte) []float32 {
	k := scale(b)
	v := make([]float32, len(b)-4)
	for i := range v {
		v[i] = float32(int8(b[4+i])) * k
	}
	return v
}

func dot(b []byte, q []float32) float32 {
	var s float32
	for i, x := range q {
		s += float32(int8(b[4+i])) * x
	}
	return s * scale(b)
}

// Stats says how many notes and chunks the index holds, and how many notes wait
// for their vectors.
type Stats struct{ Documents, Chunks, Pending int }

func (ix *Index) Stats() (s Stats, err error) {
	err = ix.db.QueryRow(`SELECT (SELECT COUNT(*) FROM docs), (SELECT COUNT(*) FROM chunks),
		(SELECT COUNT(*) FROM docs WHERE embedded=0)`).Scan(&s.Documents, &s.Chunks, &s.Pending)
	return s, err
}
