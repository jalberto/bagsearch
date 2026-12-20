package setup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func archive(t *testing.T) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	add := func(h tar.Header, body string) {
		h.Size = int64(len(body))
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		tw.Write([]byte(body))
	}
	add(tar.Header{Name: "llama-b1/libllama.so.0.0.8121", Mode: 0o755, Typeflag: tar.TypeReg}, "lib")
	add(tar.Header{Name: "llama-b1/libllama.so", Typeflag: tar.TypeSymlink, Linkname: "libllama.so.0.0.8121"}, "")
	add(tar.Header{Name: "llama-b1/libevil.so", Typeflag: tar.TypeSymlink, Linkname: "../../etc/passwd"}, "")
	add(tar.Header{Name: "llama-b1/llama-cli", Mode: 0o755, Typeflag: tar.TypeReg}, "program")
	tw.Close()
	gz.Close()
	sum := sha256.Sum256(buf.Bytes())
	return buf.Bytes(), hex.EncodeToString(sum[:])
}

func TestEnsureDownloadsLibrariesAndModelAndChecksHashes(t *testing.T) {
	t.Setenv("BAGSEARCH_CACHE", t.TempDir())
	body, sum := archive(t)
	mux := http.NewServeMux()
	mux.HandleFunc("/lib", func(w http.ResponseWriter, r *http.Request) { w.Write(body) })
	mux.HandleFunc("/resolve/m.gguf", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/cdn/m", http.StatusFound) })
	mux.HandleFunc("/cdn/m", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("granite")) })
	srv := httptest.NewServer(mux)
	defer srv.Close()

	key := runtime.GOOS + "/" + runtime.GOARCH
	oldA, oldBase, oldM := assets[key], releaseBase, Models[DefaultModel]
	defer func() { assets[key], releaseBase, Models[DefaultModel] = oldA, oldBase, oldM }()
	releaseBase = srv.URL + "/"
	good := sha256.Sum256([]byte("granite"))

	// Wrong hashes: both refused, nothing left behind.
	assets[key] = asset{"lib", strings.Repeat("0", 64)}
	Models[DefaultModel] = Model{File: "m.gguf", URL: srv.URL + "/resolve/m.gguf", SHA: strings.Repeat("0", 64)}
	err := Ensure(context.Background(), Options{NoGPU: true})
	if err == nil || strings.Count(err.Error(), "not used") != 2 {
		t.Fatalf("wrong hashes: %v", err)
	}
	for _, p := range []string{"lib", "models/m.gguf"} {
		if _, err := os.Stat(filepath.Join(Dir(), p)); err == nil {
			t.Errorf("%s kept with a wrong hash", p)
		}
	}
	if left, _ := filepath.Glob(filepath.Join(Dir(), "models", ".*")); len(left) > 0 {
		t.Errorf("temp files left: %v", left)
	}

	// Right hashes: libraries land flat, links kept, nothing else; the model
	// comes through the redirect.
	assets[key] = asset{"lib", sum}
	Models[DefaultModel] = Model{File: "m.gguf", URL: srv.URL + "/resolve/m.gguf", SHA: hex.EncodeToString(good[:])}
	if err := Ensure(context.Background(), Options{NoGPU: true}); err != nil {
		t.Fatal(err)
	}
	names, _ := os.ReadDir(filepath.Join(Dir(), "lib"))
	var got []string
	for _, n := range names {
		got = append(got, n.Name())
	}
	if strings.Join(got, " ") != "libllama.so libllama.so.0.0.8121" {
		t.Errorf("library folder: %v", got)
	}
	if to, _ := os.Readlink(filepath.Join(Dir(), "lib", "libllama.so")); to != "libllama.so.0.0.8121" {
		t.Errorf("link: %q", to)
	}
	if b, _ := os.ReadFile(filepath.Join(Dir(), "models", "m.gguf")); string(b) != "granite" {
		t.Errorf("model: %q", b)
	}
	if c := Config("", 0); c == nil || filepath.Base(c.Model) != "m.gguf" {
		t.Errorf("config after setup: %+v", c)
	}
}

func TestConfigIsNilWithoutFilesAndAPathNeedsNoDownload(t *testing.T) {
	t.Setenv("BAGSEARCH_CACHE", t.TempDir())
	if Config("", 0) != nil {
		t.Error("config without files")
	}
	own := filepath.Join(t.TempDir(), "own.gguf")
	os.WriteFile(own, []byte("x"), 0o644)
	os.MkdirAll(filepath.Join(Dir(), "lib"), 0o755)
	// lib exists and the model is a path: nothing to fetch, and no network.
	if err := Ensure(context.Background(), Options{Model: own, NoGPU: true}); err != nil {
		t.Fatal(err)
	}
	if c := Config(own, 0); c == nil || c.Model != own {
		t.Errorf("own model path: %+v", c)
	}
}

func TestLockFileWaitsForTheHolder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.lock")
	unlock, err := lockFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := make(chan struct{})
	go func() {
		u, _ := lockFile(path)
		close(got)
		u()
	}()
	select {
	case <-got:
		t.Fatal("second lock taken while the first is held")
	case <-time.After(200 * time.Millisecond):
	}
	unlock()
	<-got
}
