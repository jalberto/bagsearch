package search

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

// SyncStats says what a sync changed.
type SyncStats struct {
	Files, Changed, Removed int
}

type file struct {
	rel, text, hash string
}

// Sync brings the index up to date with the files: new and changed notes are
// indexed again, removed ones leave. Goroutines read and hash the files; this
// one writes, all in one transaction, so a sync that stops leaves the index as
// it was.
func (ix *Index) Sync() (SyncStats, error) {
	var st SyncStats
	known := map[string][2]string{} // path -> id, hash
	rows, err := ix.db.Query(`SELECT id, path, hash FROM docs`)
	if err != nil {
		return st, err
	}
	for rows.Next() {
		var id, p, h string
		if err := rows.Scan(&id, &p, &h); err != nil {
			rows.Close()
			return st, err
		}
		known[p] = [2]string{id, h}
	}
	rows.Close()

	var paths []string
	err = filepath.WalkDir(ix.Root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != ix.Root && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(d.Name(), ".md") {
			rel, _ := filepath.Rel(ix.Root, path)
			paths = append(paths, rel)
		}
		return nil
	})
	if err != nil {
		return st, err
	}
	st.Files = len(paths)

	// Readers hash every file; only changed ones go on to the writer.
	in := make(chan string)
	changed := make(chan file)
	var readErr error
	var errOnce sync.Once
	var wg sync.WaitGroup
	for i := 0; i < runtime.NumCPU(); i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for rel := range in {
				data, err := os.ReadFile(filepath.Join(ix.Root, rel))
				if err != nil {
					errOnce.Do(func() { readErr = err })
					continue
				}
				sum := sha256.Sum256(data)
				h := hex.EncodeToString(sum[:])
				if k, ok := known[rel]; ok && k[1] == h {
					continue
				}
				changed <- file{rel, string(data), h}
			}
		}()
	}
	go func() {
		for _, p := range paths {
			in <- p
		}
		close(in)
		wg.Wait()
		close(changed)
	}()

	tx, err := ix.db.Begin()
	if err != nil {
		for range changed {
		}
		return st, err
	}
	defer tx.Rollback()
	var writeErr error
	for f := range changed {
		if writeErr == nil {
			writeErr = putDoc(tx, f)
			st.Changed++
		}
	}
	if readErr != nil {
		return st, readErr
	}
	if writeErr != nil {
		return st, writeErr
	}
	seen := make(map[string]bool, len(paths))
	for _, p := range paths {
		seen[p] = true
	}
	for p, k := range known {
		if !seen[p] {
			st.Removed++
			for _, q := range []string{`DELETE FROM docs WHERE id=?`, `DELETE FROM docs_fts WHERE rowid=?`} {
				if _, err := tx.Exec(q, k[0]); err != nil {
					return st, err
				}
			}
		}
	}
	return st, tx.Commit()
}

func putDoc(tx *sql.Tx, f file) error {
	n := ParseNote(f.rel, f.text)
	var id int64
	err := tx.QueryRow(`SELECT id FROM docs WHERE path=?`, f.rel).Scan(&id)
	switch {
	case err == sql.ErrNoRows:
		r, err := tx.Exec(`INSERT INTO docs(path, title, hash) VALUES (?,?,?)`, f.rel, n.Title, f.hash)
		if err != nil {
			return err
		}
		id, _ = r.LastInsertId()
	case err != nil:
		return err
	default:
		if _, err := tx.Exec(`DELETE FROM docs_fts WHERE rowid=?`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE docs SET title=?, hash=? WHERE id=?`, n.Title, f.hash, id); err != nil {
			return err
		}
	}
	_, err = tx.Exec(`INSERT INTO docs_fts(rowid, title, body) VALUES (?,?,?)`, id, n.Title, n.Summary+"\n\n"+n.Body)
	return err
}
