package main

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/jalberto/bagsearch/search"
	"github.com/jalberto/bagsearch/setup"
)

type options struct {
	model   string
	workers int
	device  search.Device
	mode    search.Mode
	limit   int
	sync    bool // before a search
	json    bool
	exclude []string
	tracked bool
}

// several runs sync or search over more than one folder in one process.
func several(roots, args []string, o options) error {
	sync := args[0] == "sync"
	if !sync && len(args) < 2 {
		return errors.New("search needs words")
	}
	if o.mode != search.ModeKeyword && o.mode != search.ModeSemantic && o.mode != search.ModeHybrid {
		return fmt.Errorf("unknown mode %q", o.mode)
	}
	var cfg *search.Config
	if o.model != "none" {
		if sync || o.sync {
			ensure(o.model)
		}
		if cfg = setup.Config(o.model, o.workers); cfg != nil {
			cfg.Device = o.device
		}
	}
	if sync {
		return syncFolders(roots, o, cfg, os.Stdout)
	}
	if o.sync {
		if err := syncFolders(roots, o, cfg, os.Stderr); err != nil {
			return fmt.Errorf("sync before the search: %w", err)
		}
	}
	hits, err := searchFolders(roots, cfg, strings.Join(args[1:], " "), o.mode, o.limit)
	if err == nil {
		show(hits, o.json)
	}
	return err
}

// folder is one of several -root folders, with its open index and its hits.
type folder struct {
	root string
	ix   *search.Index
	hits []search.Hit
	err  error
}

// eachFolder runs do on the open index of every folder, workers at a time, and
// names on stderr the folders that fail: one broken folder must not hide the others.
func eachFolder(roots []string, workers int, do func(*folder) error) ([]folder, error) {
	if err := os.MkdirAll(filepath.Join(setup.Dir(), "index"), 0o755); err != nil {
		return nil, err
	}
	fs := make([]folder, len(roots))
	slots := make(chan struct{}, workers)
	var wg sync.WaitGroup
	for i, root := range roots {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			f := &fs[i]
			if f.root, f.err = filepath.Abs(root); f.err != nil {
				return
			}
			if _, f.err = os.Stat(f.root); f.err != nil { // or a mistyped root gets an empty index
				return
			}
			if f.ix, f.err = search.Open(defaultDB(f.root), f.root); f.err != nil {
				return
			}
			defer f.ix.Close()
			f.err = do(f)
		})
	}
	wg.Wait()
	failed := 0
	for _, f := range fs {
		if f.err != nil {
			failed++
			fmt.Fprintf(os.Stderr, "bagsearch: %s: %v\n", f.root, f.err)
		}
	}
	if failed == len(fs) {
		return nil, fmt.Errorf("no folder of %d could be used", failed)
	}
	return fs, nil
}

// syncFolders syncs one folder at a time: each sync already uses every core.
func syncFolders(roots []string, o options, cfg *search.Config, out *os.File) error {
	if cfg != nil {
		// llama.cpp loads once per process, for the CPU or the GPU, so the notes that
		// wait in all the folders choose, not those of the first folder.
		waiting := 0
		if _, err := eachFolder(roots, 1, func(f *folder) error {
			f.ix.Exclude, f.ix.Tracked = o.exclude, o.tracked
			if _, err := f.ix.Sync(); err != nil {
				return err
			}
			st, err := f.ix.Stats()
			waiting += st.Pending
			return err
		}); err != nil {
			return err
		}
		if waiting >= search.GPUWorkThreshold {
			search.GPUWorkThreshold = 0
		} else {
			search.GPUWorkThreshold = math.MaxInt
		}
	}
	_, err := eachFolder(roots, 1, func(f *folder) error {
		f.ix.Cfg, f.ix.Exclude, f.ix.Tracked = cfg, o.exclude, o.tracked
		fmt.Fprint(out, f.root, ": ")
		return runSync(f.ix, out)
	})
	return err
}

// searchFolders ranks the hits of all the folders together. The question is
// embedded once, and every folder has the same model, so the scores compare.
func searchFolders(roots []string, cfg *search.Config, q string, mode search.Mode, limit int) ([]search.Hit, error) {
	var qv []float32
	if cfg != nil && mode != search.ModeKeyword {
		one := *cfg
		one.Workers = 1
		emb, err := search.NewEmbedder(one, one.Choose(1))
		if err != nil {
			return nil, err
		}
		qv, err = emb.EmbedQuery(q)
		emb.Close()
		if err != nil {
			return nil, err
		}
	}
	fs, err := eachFolder(roots, 8, func(f *folder) (err error) {
		if empty, err := f.ix.Empty(); err == nil && empty {
			fmt.Fprintf(os.Stderr, "bagsearch: nothing is indexed for %s\n", f.root)
		}
		if qv == nil {
			f.hits, err = f.ix.SearchFiltered(q, search.ModeKeyword, limit, nil)
			return err
		}
		cands, err := f.ix.Candidates(q, qv, limit)
		for _, c := range cands {
			if mode == search.ModeSemantic {
				c.Score = c.Cos
			}
			f.hits = append(f.hits, c.Hit)
		}
		f.hits = f.ix.Snippets(f.hits, q)
		return err
	})
	if err != nil {
		return nil, err
	}
	var all []search.Hit
	for _, f := range fs {
		for _, h := range f.hits {
			h.Path = filepath.Join(f.root, h.Path)
			all = append(all, h)
		}
	}
	sort.SliceStable(all, func(a, b int) bool { return all[a].Score > all[b].Score })
	return all[:min(limit, len(all))], nil
}
