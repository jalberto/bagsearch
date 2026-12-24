// Package setup fetches what semantic search needs on a host that has
// nothing: the llama.cpp libraries of one pinned release and an embedding
// model. Every download is checked against a SHA-256 written in this file, so
// a changed or swapped file is refused. Keyword search needs none of it.
package setup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/jalberto/bagsearch/internal/lock"
	"github.com/jalberto/bagsearch/search"
)

// LlamaTag is the llama.cpp release the libraries come from, the one yzma
// 1.10.0 and the models were tested with.
const LlamaTag = "b8121"

// Model is a GGUF embedding model that Ensure can download.
type Model struct {
	File        string // name in the models folder
	URL         string // Hugging Face "resolve" address; redirects are followed
	SHA         string // SHA-256 of the file
	QueryPrefix string // text before each query, for models that want one
	DocPrefix   string // text before each chunk
}

// DefaultModel names the model used when none is asked for.
const DefaultModel = "granite-multilingual"

// Models are the models known by name. IBM's Granite Embedding 107M
// multilingual (Apache 2.0, 100+ languages, 384 dimensions) is the default:
// Bartowski's Q8_0 conversion, 115 MB. "granite-en-es" is the same model with
// its vocabulary trimmed to English and Spanish (scripts/trim_vocab.py), 31.5
// MB, from this repository's release model-granite-en-es-1. Your own model is
// used by path.
var Models = map[string]Model{
	"granite-en-es": {
		File: "granite-107m-en-es-q8_0.gguf",
		URL:  "https://github.com/jalberto/bagsearch/releases/download/model-granite-en-es-1/granite-107m-en-es-q8_0.gguf",
		SHA:  "1ec7d633cb1abbd9a9a7f48a4e0a91aa6618455817a7962dce7a98278e1ab0ae",
	},
	"granite-multilingual": {
		File: "granite-embedding-107m-multilingual-Q8_0.gguf",
		URL:  "https://huggingface.co/bartowski/granite-embedding-107m-multilingual-GGUF/resolve/main/granite-embedding-107m-multilingual-Q8_0.gguf",
		SHA:  "15691dfe830257f569a1e3521977351d16eac18e48e414908dc98ed9b8455e07",
	},
}

type asset struct{ file, sha string }

// assets are the files of the release at github.com/ggml-org/llama.cpp, by
// "os/arch" and, for the Vulkan build, "os/arch/vulkan". The SHA-256 is the
// digest GitHub shows for the asset.
var assets = map[string]asset{
	"linux/amd64":        {"llama-" + LlamaTag + "-bin-ubuntu-x64.tar.gz", "e496394d89c4a32539db64845c7b7d0a6f826efb3ba520f47025b176cf4c569a"},
	"linux/amd64/vulkan": {"llama-" + LlamaTag + "-bin-ubuntu-vulkan-x64.tar.gz", "74acc8bdbf46383d984e53af0aa06069e3fb3d0368d844d3994e7e223c3c19a1"},
	"darwin/arm64":       {"llama-" + LlamaTag + "-bin-macos-arm64.tar.gz", "acc164b85240b4dc02b03d8d54c8d70d4b65fa884d1b598fcc14314a5c4ece48"},
	"darwin/amd64":       {"llama-" + LlamaTag + "-bin-macos-x64.tar.gz", "f03be3e84f238966d7c469672ff39d1dd2c7f24fe8d55cbf0a4210a57b781332"},
}

var releaseBase = "https://github.com/ggml-org/llama.cpp/releases/download/" + LlamaTag + "/" // a test points it at a local server

// Dir is the cache folder: $BAGSEARCH_CACHE, else $XDG_CACHE_HOME/bagsearch,
// else ~/.cache/bagsearch. It holds lib/, lib-vulkan/ and models/.
func Dir() string {
	if d := os.Getenv("BAGSEARCH_CACHE"); d != "" {
		return d
	}
	if d := os.Getenv("XDG_CACHE_HOME"); d != "" {
		return filepath.Join(d, "bagsearch")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".cache", "bagsearch")
}

// Resolve turns a model setting into a file and its prefixes. The setting is
// a name from Models, or a path to a GGUF file; empty means DefaultModel.
func Resolve(model string) (path string, m Model, known bool) {
	if model == "" {
		model = DefaultModel
	}
	if m, ok := Models[model]; ok {
		return filepath.Join(Dir(), "models", m.File), m, true
	}
	return model, Model{}, false
}

// Config says where the model and the libraries are, or is nil when the model
// file or the CPU library is missing: search then runs on keywords alone. It
// never downloads; Ensure does. model is as for Resolve.
func Config(model string, workers int) *search.Config {
	path, m, _ := Resolve(model)
	cpu := filepath.Join(Dir(), "lib")
	for _, p := range []string{path, cpu} {
		if _, err := os.Stat(p); err != nil {
			return nil
		}
	}
	return &search.Config{Model: path, CPULib: cpu, GPULib: filepath.Join(Dir(), "lib-vulkan"),
		Device: search.Auto, Workers: workers, QueryPrefix: m.QueryPrefix, DocPrefix: m.DocPrefix}
}

// HasGPU says if this host can run the Vulkan build: a render node and the
// Vulkan loader. llama.cpp makes the final check when it loads.
func HasGPU() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	if n, _ := filepath.Glob("/dev/dri/renderD*"); len(n) == 0 {
		return false
	}
	for _, g := range []string{"/usr/lib*/libvulkan.so.1", "/usr/lib/*/libvulkan.so.1", "/lib*/libvulkan.so.1"} {
		if n, _ := filepath.Glob(g); len(n) > 0 {
			return true
		}
	}
	return false
}

// Options says what Ensure fetches.
type Options struct {
	Model string // a name from Models, or a path (nothing to fetch); empty: DefaultModel
	NoGPU bool   // skip the Vulkan libraries even when a GPU is found
}

var lockFile = lock.File

// Ensure downloads what is missing: the CPU libraries, the Vulkan ones when a
// GPU is found, and the named model. It returns at once when all are there.
// One process downloads at a time; the others wait and find the files.
func Ensure(ctx context.Context, o Options) error {
	cache := Dir()
	path, m, known := Resolve(o.Model)
	need := func() (lib, gpu, model bool) {
		_, e1 := os.Stat(filepath.Join(cache, "lib"))
		_, e2 := os.Stat(filepath.Join(cache, "lib-vulkan"))
		_, e3 := os.Stat(path)
		return e1 != nil, e2 != nil && !o.NoGPU && HasGPU(), e3 != nil && known
	}
	if l, g, mo := need(); !l && !g && !mo {
		return nil
	}
	if err := os.MkdirAll(cache, 0o755); err != nil {
		return err
	}
	unlock, err := lockFile(filepath.Join(cache, "download.lock"))
	if err != nil {
		return err
	}
	defer unlock()
	lib, gpu, model := need() // another process may have finished meanwhile
	var errs []error
	arch := runtime.GOOS + "/" + runtime.GOARCH
	for _, d := range []struct {
		do         bool
		key, where string
	}{{lib, arch, "lib"}, {gpu, arch + "/vulkan", "lib-vulkan"}} {
		if !d.do {
			continue
		}
		a, ok := assets[d.key]
		if !ok {
			errs = append(errs, fmt.Errorf("no llama.cpp %s build is pinned for %s: copy its libraries to %s", LlamaTag, d.key, filepath.Join(cache, d.where)))
			continue
		}
		if err := downloadLibs(ctx, releaseBase+a.file, a.sha, filepath.Join(cache, d.where)); err != nil {
			errs = append(errs, fmt.Errorf("download %s: %w", a.file, err))
		}
	}
	if model {
		if err := downloadFile(ctx, m.URL, m.SHA, path); err != nil {
			errs = append(errs, fmt.Errorf("download %s: %w", m.File, err))
		}
	}
	return errors.Join(errs...)
}

// downloadFile gets url into a file of its own, checks its SHA-256 and moves it
// to dest. A file with another hash is deleted and nothing is moved.
func downloadFile(ctx context.Context, url, wantSHA, dest string) error {
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(dest), "."+filepath.Base(dest)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	got, err := fetchTo(ctx, url, tmp)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if got != wantSHA {
		return fmt.Errorf("sha256 is %s, pinned %s: not used", got, wantSHA)
	}
	return os.Rename(tmp.Name(), dest)
}

// fetchTo copies the body of url to w and returns its SHA-256.
func fetchTo(ctx context.Context, url string, w io.Writer) (string, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", url, nil)
	if err != nil {
		return "", err
	}
	resp, err := (&http.Client{Timeout: 10 * time.Minute}).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("%s", resp.Status)
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(w, h), resp.Body); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

var libName = regexp.MustCompile(`^lib.*\.(so|dylib)(\.|$)`)

// downloadLibs gets a llama.cpp release archive, checks its SHA-256, and puts
// its libraries, and nothing else, in a new folder dest.
func downloadLibs(ctx context.Context, url, wantSHA, dest string) error {
	parent := filepath.Dir(dest)
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return err
	}
	arc := filepath.Join(parent, "."+filepath.Base(dest)+".tar.gz")
	f, err := os.Create(arc)
	if err != nil {
		return err
	}
	defer os.Remove(arc)
	got, err := fetchTo(ctx, url, f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if got != wantSHA {
		return fmt.Errorf("sha256 is %s, pinned %s: not used", got, wantSHA)
	}
	tmp, err := os.MkdirTemp(parent, "."+filepath.Base(dest)+".*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := extractLibs(arc, tmp); err != nil {
		return err
	}
	return os.Rename(tmp, dest)
}

// extractLibs writes the library files of a .tar.gz into dir, flat, whatever
// folder they were in. Links are kept when they point to a file next to them.
func extractLibs(archive, dir string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	tr := tar.NewReader(gz)
	n := 0
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		name := filepath.Base(h.Name)
		if !libName.MatchString(name) {
			continue
		}
		to := filepath.Join(dir, name)
		switch h.Typeflag {
		case tar.TypeReg:
			out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o755)
			if err != nil {
				return err
			}
			_, err = io.Copy(out, tr)
			if cerr := out.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return err
			}
		case tar.TypeSymlink:
			if h.Linkname != filepath.Base(h.Linkname) || strings.HasPrefix(h.Linkname, ".") {
				continue
			}
			if err := os.Symlink(h.Linkname, to); err != nil {
				return err
			}
		default:
			continue
		}
		n++
	}
	if n == 0 {
		return errors.New("the archive holds no libraries")
	}
	return nil
}
