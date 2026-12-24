// Command bagsearch searches a folder of Markdown notes with keywords, with
// meaning, or both. See the README.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jalberto/bagsearch/search"
	"github.com/jalberto/bagsearch/setup"
)

const usage = `usage: bagsearch [flags] <command> [words]

commands:
  setup    download the llama.cpp libraries and the embedding model
  sync     index the notes under -root (downloads what is missing first)
  search   find notes: bagsearch search how do we deploy
           sync first, then search: bagsearch -sync search how do we deploy
  list     every note that passes the -filter flags, by path
  where    print the index file and the model in use

flags:`

type multi []string

func (m *multi) String() string     { return strings.Join(*m, ",") }
func (m *multi) Set(s string) error { *m = append(*m, s); return nil }

func main() {
	var roots, exclude multi
	flag.Var(&roots, "root", "folder of notes; repeat to sync or search several, with one ranking and full paths (default \".\")")
	flag.Var(&exclude, "exclude", "sync: a .gitignore pattern of notes to leave out, such as test/; repeat to add, and give the same ones each time")
	db := flag.String("db", "", "index file; default: one per root under the cache folder")
	model := flag.String("model", envOr("BAGSEARCH_MODEL", setup.DefaultModel), `model: a name ("granite-multilingual"), the path of a GGUF file, or "none" for keyword search only`)
	tracked := flag.Bool("tracked", false, "sync: only the notes that git tracks")
	limit := flag.Int("limit", 10, "notes to return")
	mode := flag.String("mode", "hybrid", "keyword, semantic or hybrid")
	asJSON := flag.Bool("json", false, "print hits as JSON")
	device := flag.String("device", envOr("BAGSEARCH_DEVICE", "auto"), "auto, cpu or gpu; auto uses the GPU for large syncs only")
	workers := flag.Int("workers", 0, "contexts embedding at once; 0 picks by device")
	syncFirst := flag.Bool("sync", false, "search: run a sync first; its messages go to stderr")
	noGPU := flag.Bool("no-gpu", false, "setup: do not download the Vulkan libraries")
	flag.IntVar(&search.GPUWorkThreshold, "gpu-threshold", search.GPUWorkThreshold, "chunks from which auto uses the GPU")
	var filters multi
	flag.Var(&filters, "filter", "front-matter filter such as status=todo or type!=note; repeat to add (all must hold)")
	flag.Usage = func() { fmt.Fprintln(os.Stderr, usage); flag.PrintDefaults() }
	flag.Parse()
	args := flag.Args()
	if len(args) == 0 {
		flag.Usage()
		os.Exit(2)
	}
	switch search.Device(*device) {
	case search.Auto, search.CPU, search.GPU:
	default:
		fail(fmt.Errorf("-device must be auto, cpu or gpu, not %q", *device))
	}
	if *syncFirst && (args[0] != "search" || len(args) < 2) {
		fmt.Fprintln(os.Stderr, "bagsearch: -sync goes with search and its words: bagsearch -sync search how do we deploy")
		os.Exit(2)
	}
	keywordsOnly := *model == "none"
	if args[0] == "setup" {
		if keywordsOnly {
			fail(fmt.Errorf(`-model none needs nothing to set up`))
		}
		if err := setup.Ensure(context.Background(), setup.Options{Model: *model, NoGPU: *noGPU}); err != nil {
			fail(err)
		}
		path, _, _ := setup.Resolve(*model)
		fmt.Println("ready:", path)
		return
	}
	if len(roots) > 1 {
		if (args[0] != "sync" && args[0] != "search") || *db != "" || len(filters) > 0 {
			fmt.Fprintln(os.Stderr, "bagsearch: several -root folders go with sync or search, without -db or -filter")
			os.Exit(2)
		}
		if err := several(roots, args, options{*model, *workers, search.Device(*device), search.Mode(*mode), *limit, *syncFirst, *asJSON, exclude, *tracked}); err != nil {
			fail(err)
		}
		return
	}
	if len(roots) == 0 {
		roots = multi{"."}
	}
	abs, err := filepath.Abs(roots[0])
	if err != nil {
		fail(err)
	}
	if *db == "" {
		*db = defaultDB(abs)
	}
	if args[0] == "where" {
		path, _, _ := setup.Resolve(*model)
		fmt.Printf("index %s\nmodel %s\ncache %s\n", *db, path, setup.Dir())
		return
	}
	if (args[0] == "sync" || *syncFirst) && !keywordsOnly {
		ensure(*model)
	}
	if err := os.MkdirAll(filepath.Dir(*db), 0o755); err != nil {
		fail(err)
	}
	ix, err := search.Open(*db, abs)
	if err != nil {
		fail(err)
	}
	defer ix.Close()
	ix.Exclude, ix.Tracked = exclude, *tracked
	if !keywordsOnly {
		if cfg := setup.Config(*model, *workers); cfg != nil {
			cfg.Device = search.Device(*device)
			ix.Cfg = cfg
		}
	}
	fs, err := search.ParseFilters(filters)
	if err != nil {
		fail(err)
	}
	switch args[0] {
	case "sync":
		if err := runSync(ix, os.Stdout); err != nil {
			fail(err)
		}
	case "search", "list":
		if *syncFirst {
			if err := runSync(ix, os.Stderr); err != nil { // no search: old hits would look fresh
				fail(fmt.Errorf("sync before the search: %w", err))
			}
		}
		var hits []search.Hit
		empty, err := ix.Empty()
		if err != nil {
			fail(err)
		}
		if empty { // to stderr, exit 0: a folder may hold no notes
			fmt.Fprintf(os.Stderr, "bagsearch: nothing is indexed for %s: check -root, then run sync\n", abs)
		}
		if args[0] == "list" {
			hits, err = ix.List(fs)
		} else {
			if len(args) < 2 {
				fail(fmt.Errorf("search needs words"))
			}
			m := search.Mode(*mode)
			if ix.Cfg == nil && m != search.ModeKeyword {
				m = search.ModeKeyword // no model: the only mode there is
			}
			hits, err = ix.SearchFiltered(strings.Join(args[1:], " "), m, *limit, fs)
		}
		if err != nil {
			fail(err)
		}
		show(hits, *asJSON)
	default:
		flag.Usage()
		os.Exit(2)
	}
}

// ensure downloads what a sync lacks; without it the sync indexes keywords only.
func ensure(model string) {
	if err := setup.Ensure(context.Background(), setup.Options{Model: model}); err != nil {
		fmt.Fprintln(os.Stderr, "bagsearch: semantic search is off for this sync:", err)
	}
}

func runSync(ix *search.Index, out io.Writer) error {
	t := time.Now()
	st, err := ix.Sync()
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "%d files, %d changed, %d removed, %d chunks embedded in %.1fs", st.Files, st.Changed, st.Removed, st.Chunks, time.Since(t).Seconds())
	if st.Skipped > 0 {
		fmt.Fprintf(out, ", %d skipped (not text, too large or not a plain file)", st.Skipped)
	}
	if st.Device != "" {
		fmt.Fprintf(out, " on the %s", st.Device)
	}
	if ix.Cfg == nil {
		fmt.Fprint(out, " (keywords only: no model)")
	}
	fmt.Fprintln(out)
	return nil
}

func show(hits []search.Hit, asJSON bool) {
	if asJSON {
		json.NewEncoder(os.Stdout).Encode(hits)
		return
	}
	for _, h := range hits {
		lines := ""
		if h.From > 0 {
			lines = fmt.Sprintf(":%d-%d", h.From, h.To)
		}
		fmt.Printf("%.3f  %s%s  %s\n", h.Score, h.Path, lines, h.Title)
	}
}

// defaultDB is one file per root, so two folders never share an index.
func defaultDB(root string) string {
	sum := sha256.Sum256([]byte(root))
	return filepath.Join(setup.Dir(), "index", filepath.Base(root)+"-"+hex.EncodeToString(sum[:4])+".sqlite")
}

func envOr(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "bagsearch:", err)
	os.Exit(1)
}
