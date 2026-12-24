package search

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"unicode/utf8"

	"github.com/jalberto/bagsearch/internal/lock"
)

// SyncStats says what a sync changed.
type SyncStats struct {
	Files, Changed, Removed, Chunks int
	Skipped                         int // files left out: not text, too large, or not a plain file
	Device                          Device
}

type file struct {
	rel, text, hash string
}

// Sync brings the index up to date with the files: new and changed notes are
// indexed and embedded again, removed ones leave. A new model or chunker
// embeds every note again.
//
// It runs as a pipeline. Goroutines read and hash the files; one goroutine
// owns every write to SQLite, so the database never sees two writers; the
// model's workers embed batches of chunks packed from many notes at once. A
// note's vectors are written in one transaction when its last chunk is done:
// a sync that stops half way leaves no note half embedded.
func (ix *Index) Sync() (SyncStats, error) {
	var st SyncStats
	if ix.Cfg != nil {
		h, err := fileHash(ix.Cfg.Model)
		if err != nil {
			return st, err
		}
		fp := h[:16] + "|" + chunkerVersion
		var old string
		ix.db.QueryRow(`SELECT value FROM meta WHERE key='vectors'`).Scan(&old)
		if old != fp {
			// The new fingerprint goes in with the wipe, so a sync that stops
			// half way keeps its whole notes and the next one goes on.
			if _, err := ix.db.Exec(`BEGIN; DELETE FROM chunks; UPDATE docs SET embedded=0;
				INSERT OR REPLACE INTO meta VALUES ('vectors', ?); COMMIT`, fp); err != nil {
				return st, err
			}
		}
	}
	if err := ix.syncText(&st); err != nil {
		return st, err
	}
	if ix.Cfg == nil {
		return st, nil
	}
	n, err := ix.embedPending(&st)
	st.Chunks = n
	return st, err
}

// syncText reads the files in parallel and writes the keyword index in one
// transaction.
func (ix *Index) syncText(st *SyncStats) error {
	known := map[string][2]string{} // path -> id, hash
	rows, err := ix.db.Query(`SELECT id, path, hash FROM docs`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var id, p, h string
		if err := rows.Scan(&id, &p, &h); err != nil {
			rows.Close()
			return err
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
		// A link to a file outside the bag would put that file in the index and its hits.
		// ._name.md is a macOS resource fork: binary, never a note.
		if strings.HasSuffix(d.Name(), ".md") && !strings.HasPrefix(d.Name(), "._") && d.Type().IsRegular() {
			rel, _ := filepath.Rel(ix.Root, path)
			paths = append(paths, rel)
		}
		return nil
	})
	if err != nil {
		return err
	}
	st.Files = len(paths)

	root, err := os.OpenRoot(ix.Root)
	if err != nil {
		return err
	}
	defer root.Close()
	var skipped atomic.Int64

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
				data, err := readNote(root, rel)
				if errors.Is(err, errSkipNote) {
					skipped.Add(1)
					continue
				}
				if err != nil {
					errOnce.Do(func() { readErr = err })
					continue
				}
				if !isText(data) { // the tokenizer takes a C string, and one such file aborted the whole sync
					skipped.Add(1)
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
		return err
	}
	defer tx.Rollback()
	var writeErr error
	for f := range changed {
		if writeErr == nil {
			writeErr = putDoc(tx, f)
			st.Changed++
		}
	}
	st.Skipped = int(skipped.Load())
	if readErr != nil {
		return readErr
	}
	if writeErr != nil {
		return writeErr
	}
	seen := make(map[string]bool, len(paths))
	for _, p := range paths {
		seen[p] = true
	}
	for p, k := range known {
		if !seen[p] {
			st.Removed++
			for _, q := range []string{`DELETE FROM docs WHERE id=?`, deleteSections, `DELETE FROM chunks WHERE doc_id=?`, `DELETE FROM fields WHERE doc_id=?`} {
				if _, err := tx.Exec(q, k[0]); err != nil {
					return err
				}
			}
		}
	}
	return tx.Commit()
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
		for _, q := range []string{deleteSections, `DELETE FROM chunks WHERE doc_id=?`, `DELETE FROM fields WHERE doc_id=?`} {
			if _, err := tx.Exec(q, id); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`UPDATE docs SET title=?, hash=?, embedded=0 WHERE id=?`, n.Title, f.hash, id); err != nil {
			return err
		}
	}
	for _, r := range Fields(f.text) {
		if _, err := tx.Exec(`INSERT INTO fields(doc_id, key, value, num) VALUES (?,?,?,?)`, id, r.Key, r.Value, r.Num); err != nil {
			return err
		}
	}
	ids := strings.TrimSuffix(f.rel, ".md") + " " + f.hash[:6]
	title := clipTitle(n.Title)
	for i, s := range Chunk(n, sectionTokens, roughTokens) {
		body := strings.TrimSpace(strings.TrimPrefix(s.Text, title))
		if _, err := tx.Exec(`INSERT INTO docs_fts(rowid, title, body, ids) VALUES (?,?,?,?)`, id<<sectionBits|int64(i), title, body, ids); err != nil {
			return err
		}
	}
	return nil
}

// deleteSections takes the note's id, as a number or as text. It names a range,
// so a changed note does not read every row of the table.
const deleteSections = `DELETE FROM docs_fts WHERE rowid >= CAST(?1 AS INTEGER)<<24 AND rowid < (CAST(?1 AS INTEGER)+1)<<24`

// Keyword sections have the size of the embedded ones, but by a rough count:
// a keyword-only sync has no tokenizer.
const sectionTokens = 512

func roughTokens(s string) int { return (len(s) + 2) / 3 }

// A piece is one chunk on its way through the pipeline.
type piece struct {
	doc  int64
	seq  int
	of   int // chunks in its note
	text string
	head string // heading path and lines of the section, as in Section
	from int
	to   int
	vec  []float32
}

// bytesPerChunk turns the pending text into a guess of the chunks to embed,
// to pick the device before the model, and so its tokenizer, is loaded.
const bytesPerChunk = 1500

// commitEvery is how many notes the writer puts in one transaction.
const commitEvery = 64

type doc struct {
	id   int64
	path string
}

func (ix *Index) pending() ([]doc, error) {
	rows, err := ix.db.Query(`SELECT id, path FROM docs WHERE embedded=0`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var todo []doc
	for rows.Next() {
		var d doc
		if err := rows.Scan(&d.id, &d.path); err != nil {
			return nil, err
		}
		todo = append(todo, d)
	}
	return todo, rows.Err()
}

func (ix *Index) embedPending(st *SyncStats) (int, error) {
	todo, err := ix.pending()
	if err != nil || len(todo) == 0 {
		return 0, err
	}
	unlock, err := lock.File(ix.lock)
	if err != nil {
		return 0, err
	}
	defer unlock()
	todo, err = ix.pending() // another sync may have embedded them meanwhile
	if err != nil || len(todo) == 0 {
		return 0, err
	}
	root, err := os.OpenRoot(ix.Root)
	if err != nil {
		return 0, err
	}
	defer root.Close()
	var bytes int64
	for _, d := range todo {
		if fi, err := root.Stat(d.path); err == nil {
			bytes += fi.Size()
		}
	}
	emb, err := ix.embedder(int(bytes/bytesPerChunk) + len(todo))
	if err != nil {
		return 0, err
	}
	st.Device = emb.Device

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var firstErr error
	var errOnce sync.Once
	fail := func(err error) {
		errOnce.Do(func() { firstErr = err; cancel() })
	}
	max := emb.MaxTokens() - countTokens(emb, emb.DocPrefix)

	// Stage 1: chunkers read and split notes; the tokenizer is the slow part.
	docs := make(chan doc)
	pieces := make(chan piece, 256)
	var cw sync.WaitGroup
	for i := 0; i < runtime.NumCPU()/2+1; i++ {
		cw.Add(1)
		go func() {
			defer cw.Done()
			for d := range docs {
				data, err := readNote(root, d.path)
				if err != nil {
					fail(err)
					continue
				}
				cs := Chunk(ParseNote(d.path, string(data)), max, emb.CountTokens)
				for i, c := range cs {
					select {
					case pieces <- piece{doc: d.id, seq: i, of: len(cs), text: c.Text, head: c.Heading, from: c.From, to: c.To}:
					case <-ctx.Done():
						return
					}
				}
			}
		}()
	}
	go func() {
		defer close(docs)
		for _, d := range todo {
			select {
			case docs <- d:
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() { cw.Wait(); close(pieces) }()

	// Stage 2: the batcher packs chunks of many notes into jobs, and the
	// model's workers embed them, each on its own context.
	jobs := make(chan []piece, emb.Workers)
	go func() {
		defer close(jobs)
		var job []piece
		for p := range pieces {
			job = append(job, p)
			if len(job) == maxSeqs {
				select {
				case jobs <- job:
				case <-ctx.Done():
					return
				}
				job = nil
			}
		}
		if len(job) > 0 {
			select {
			case jobs <- job:
			case <-ctx.Done():
			}
		}
	}()
	done := make(chan piece, 256)
	var ew sync.WaitGroup
	for i := 0; i < emb.Workers; i++ {
		ew.Add(1)
		go func() {
			defer ew.Done()
			for job := range jobs {
				texts := make([]string, len(job))
				for k, p := range job {
					texts[k] = p.text
				}
				vecs, err := emb.EmbedDocs(texts)
				if err != nil {
					fail(err)
					return
				}
				for k := range job {
					job[k].vec = vecs[k]
					select {
					case done <- job[k]:
					case <-ctx.Done():
						return
					}
				}
			}
		}()
	}
	go func() { ew.Wait(); close(done) }()

	// Stage 3: the one writer. A note is written when all its chunks are in.
	total, err := ix.writeVectors(done)
	if err != nil {
		fail(err)
	}
	for range done { // let the workers finish after an error
	}
	return total, firstErr
}

func (ix *Index) writeVectors(done <-chan piece) (int, error) {
	waiting := map[int64][]piece{}
	total, notes := 0, 0
	tx, err := ix.db.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { tx.Rollback() }()
	for p := range done {
		ps := append(waiting[p.doc], p)
		if len(ps) < p.of {
			waiting[p.doc] = ps
			continue
		}
		delete(waiting, p.doc)
		if _, err := tx.Exec(`DELETE FROM chunks WHERE doc_id=?`, p.doc); err != nil {
			return total, err
		}
		for _, q := range ps {
			if _, err := tx.Exec(`INSERT INTO chunks VALUES (?,?,?,?,?,?)`, q.doc, q.seq, encode(q.vec), q.head, q.from, q.to); err != nil {
				return total, err
			}
		}
		if _, err := tx.Exec(`UPDATE docs SET embedded=1 WHERE id=?`, p.doc); err != nil {
			return total, err
		}
		total += len(ps)
		if notes++; notes%commitEvery == 0 {
			if err := tx.Commit(); err != nil {
				return total, err
			}
			if tx, err = ix.db.Begin(); err != nil {
				return total, err
			}
		}
	}
	// Whole notes are kept even when others stopped half way: those stay
	// unembedded and the next sync does them again.
	if err := tx.Commit(); err != nil {
		return total, err
	}
	if len(waiting) > 0 {
		return total, fmt.Errorf("%d notes left half embedded", len(waiting))
	}
	return total, nil
}

// isText is true for UTF-8 with no NUL byte. A note is text; a file that is not
// is left out of the index.
func isText(b []byte) bool { return utf8.Valid(b) && bytes.IndexByte(b, 0) < 0 }
