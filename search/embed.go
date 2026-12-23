package search

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sync"

	"github.com/hybridgroup/yzma/pkg/llama"
)

// Device says where the model runs.
type Device string

const (
	Auto Device = "auto" // picked by the work, see Choose
	CPU  Device = "cpu"
	GPU  Device = "gpu"
)

// Config says which model to load and how to run it.
type Config struct {
	Model       string // GGUF file
	CPULib      string // folder of llama.cpp's CPU build
	GPULib      string // folder of a llama.cpp build with a GPU backend; empty: none
	Device      Device
	Workers     int // contexts embedding at once; 0: picked by the device
	BatchTokens int // tokens in one decode, several chunks packed; 0: picked by the device
	QueryPrefix string
	DocPrefix   string
}

// GPUWorkThreshold is the number of chunks from which Auto uses the GPU,
// when there is one. On the test machine the GPU was as fast from 2 notes (about 4
// chunks) and 3.4 times as fast on all 313 notes, but holds 440 MB of GPU
// memory while it runs; below the threshold the CPU's 0.3 s is enough.
var GPUWorkThreshold = 32

// Choose picks the device for a job of about work chunks: what the setting
// says, or under Auto the GPU for a large job when a GPU and its library are
// present, and the CPU otherwise.
func (c Config) Choose(work int) Device {
	switch c.Device {
	case CPU, GPU:
		return c.Device
	}
	if work >= GPUWorkThreshold && c.gpuPresent() {
		return GPU
	}
	return CPU
}

func (c Config) gpuPresent() bool {
	if c.GPULib == "" {
		return false
	}
	if _, err := os.Stat(filepath.Join(c.GPULib, "libggml-vulkan.so")); err != nil {
		return false
	}
	render, _ := filepath.Glob("/dev/dri/renderD*")
	return len(render) > 0
}

// Embedder turns text into unit vectors. It holds one model and a pool of
// contexts. A context serves one goroutine at a time, on a locked OS thread,
// so any number of goroutines may embed at once.
type Embedder struct {
	model       llama.Model
	vocab       llama.Vocab
	nCtxTrain   int
	dim         int
	batchTokens int
	pool        chan *worker
	all         []*worker
	Device      Device // the device in use
	Workers     int
	QueryPrefix string
	DocPrefix   string
}

type worker struct {
	ctx   llama.Context
	batch llama.Batch
}

var (
	loadOnce sync.Once
	loadErr  error
	loaded   string
)

// load loads llama.cpp once per process: a loaded library cannot be swapped.
func load(dir string) error {
	loadOnce.Do(func() {
		loaded = dir
		if loadErr = llama.Load(dir); loadErr != nil {
			return
		}
		if os.Getenv("BAGSEARCH_LLAMA_DEBUG") == "" {
			llama.LogSet(llama.LogSilent())
		}
		llama.Init()
	})
	if loadErr != nil {
		return fmt.Errorf("load llama.cpp from %s: %w", dir, loadErr)
	}
	if loaded != dir {
		return fmt.Errorf("llama.cpp is loaded from %s already, not %s", loaded, dir)
	}
	return nil
}

// maxSeqs is the most chunks packed in one decode.
const maxSeqs = 64

// NewEmbedder loads the model on dev, CPU or GPU; call cfg.Choose first.
func NewEmbedder(cfg Config, dev Device) (*Embedder, error) {
	lib := cfg.CPULib
	if dev == GPU {
		lib = cfg.GPULib
	}
	if err := load(lib); err != nil {
		return nil, err
	}
	if dev == GPU && llama.GGMLBackendDeviceByType(llama.GGMLBackendDeviceTypeGPU) == 0 &&
		llama.GGMLBackendDeviceByType(llama.GGMLBackendDeviceTypeIGPU) == 0 {
		if cfg.Device == GPU {
			return nil, errors.New("llama.cpp found no GPU")
		}
		dev = CPU // the GPU build runs on the CPU too
	}
	mp := llama.ModelDefaultParams()
	place(&mp, dev)
	model, err := llama.ModelLoadFromFile(cfg.Model, mp)
	if err != nil || model == 0 {
		return nil, fmt.Errorf("load model %s: %v", cfg.Model, err)
	}
	e := &Embedder{model: model, vocab: llama.ModelGetVocab(model), dim: int(llama.ModelNEmbd(model)),
		Device: dev, QueryPrefix: cfg.QueryPrefix, DocPrefix: cfg.DocPrefix}
	// A longer input crashes BERT-style models, in llama.cpp.
	e.nCtxTrain = int(llama.ModelNCtxTrain(model))
	if e.nCtxTrain <= 0 || e.nCtxTrain > 2048 {
		e.nCtxTrain = 2048
	}
	e.batchTokens = cfg.BatchTokens
	if e.batchTokens <= 0 {
		e.batchTokens = defaultBatchTokens(dev)
	}
	if e.batchTokens < e.nCtxTrain {
		e.batchTokens = e.nCtxTrain
	}
	e.Workers = cfg.Workers
	if e.Workers <= 0 {
		e.Workers = defaultWorkers(dev)
	}
	threads := physicalCores() / e.Workers
	if threads < 1 {
		threads = 1
	}
	e.pool = make(chan *worker, e.Workers)
	for i := 0; i < e.Workers; i++ {
		cp := llama.ContextDefaultParams()
		cp.NCtx, cp.NBatch, cp.NUbatch = uint32(e.batchTokens), uint32(e.batchTokens), uint32(e.batchTokens)
		cp.NSeqMax = maxSeqs
		cp.Embeddings = 1
		cp.NThreads, cp.NThreadsBatch = int32(threads), int32(threads)
		ctx, err := llama.InitFromModel(model, cp)
		if err != nil {
			e.Close()
			return nil, fmt.Errorf("context for %s: %w", cfg.Model, err)
		}
		w := &worker{ctx: ctx, batch: llama.BatchInit(int32(e.batchTokens), 0, 1)}
		e.all = append(e.all, w)
		e.pool <- w
	}
	return e, nil
}

// place puts the model on dev. With no layers on the GPU llama.cpp still starts
// every GPU it sees, and fails where one is visible but blocked: Metal, which
// the macOS build always loads, in a sandbox. No main GPU means no GPU at all.
func place(mp *llama.ModelParams, dev Device) {
	if dev == GPU {
		mp.NGpuLayers = 999
		return
	}
	mp.NGpuLayers, mp.SplitMode, mp.MainGpu = 0, llama.SplitModeNone, -1
}

// DefaultCPUWorkers and DefaultGPUWorkers are the contexts used when the
// setting leaves it to us. On the CPU each worker gets an equal share of the
// cores; on the GPU a second context fills its batch while the first runs.
var (
	DefaultCPUWorkers = 4
	DefaultGPUWorkers = 2
)

// defaultBatchTokens: on the CPU about one chunk per decode, since packing
// more made indexing slower on the test machine (11.8 s at 512 tokens, 19 s at 4096,
// with 4 workers). On the GPU 1024: with 2 workers 3.9 s and 440 MB of GPU
// memory, against 3.6 s and 876 MB at 2048.
func defaultBatchTokens(d Device) int {
	if d == GPU {
		return 1024
	}
	return 512
}

func defaultWorkers(d Device) int {
	if d == GPU {
		return DefaultGPUWorkers
	}
	if n := physicalCores() / 4; n < DefaultCPUWorkers {
		return max(n, 1)
	}
	return DefaultCPUWorkers
}

// physicalCores guesses the cores from the logical CPUs, two threads each.
func physicalCores() int {
	return max(runtime.NumCPU()/2, 1)
}

// MaxTokens is the longest input the model reads, special tokens included.
func (e *Embedder) MaxTokens() int { return e.nCtxTrain }

// CountTokens counts the tokens of text as the model will see it. The
// vocabulary is read only, so any goroutine may call it.
func (e *Embedder) CountTokens(text string) int {
	t := llama.Tokenize(e.vocab, text, false, false)
	runtime.KeepAlive(text)
	return len(t)
}

// EmbedQuery embeds one query, with the query prefix.
func (e *Embedder) EmbedQuery(q string) ([]float32, error) {
	v, err := e.embed([]string{e.QueryPrefix + q})
	if err != nil {
		return nil, err
	}
	return v[0], nil
}

// EmbedDocs embeds chunks with the document prefix.
func (e *Embedder) EmbedDocs(texts []string) ([][]float32, error) {
	in := make([]string, len(texts))
	for i, t := range texts {
		in[i] = e.DocPrefix + t
	}
	return e.embed(in)
}

// embed tokenizes outside the pool, then takes one context and packs as many
// whole texts into each decode as the batch holds.
func (e *Embedder) embed(texts []string) ([][]float32, error) {
	toks := make([][]llama.Token, len(texts))
	for i, t := range texts {
		tk := llama.Tokenize(e.vocab, t, true, true)
		runtime.KeepAlive(t)
		if len(tk) > e.nCtxTrain {
			tk = tk[:e.nCtxTrain]
		}
		toks[i] = tk
	}
	w := <-e.pool
	defer func() { e.pool <- w }()
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	out := make([][]float32, len(texts))
	for start := 0; start < len(toks); {
		end, n := start, 0
		for end < len(toks) && end-start < maxSeqs && n+len(toks[end]) <= e.batchTokens {
			n += len(toks[end])
			end++
		}
		if err := e.decode(w, toks[start:end], out[start:end]); err != nil {
			return nil, err
		}
		start = end
	}
	return out, nil
}

func (e *Embedder) decode(w *worker, toks [][]llama.Token, out [][]float32) error {
	w.batch.Clear()
	for s, tk := range toks {
		for p, t := range tk {
			w.batch.Add(t, llama.Pos(p), []llama.SeqId{llama.SeqId(s)}, true)
		}
	}
	if mem, err := llama.GetMemory(w.ctx); err == nil && mem != 0 {
		llama.MemoryClear(mem, false)
	}
	if _, err := llama.Decode(w.ctx, w.batch); err != nil {
		return fmt.Errorf("embed: %w", err)
	}
	for s := range toks {
		v, err := llama.GetEmbeddingsSeq(w.ctx, llama.SeqId(s), int32(e.dim))
		if err != nil || v == nil {
			return fmt.Errorf("embed: no vector for sequence %d (%v)", s, err)
		}
		c := make([]float32, len(v))
		copy(c, v)
		normalize(c)
		out[s] = c
	}
	return nil
}

// Close frees the contexts and the model.
func (e *Embedder) Close() {
	for _, w := range e.all {
		llama.BatchFree(w.batch)
		llama.Free(w.ctx)
	}
	e.all = nil
	if e.model != 0 {
		llama.ModelFree(e.model)
		e.model = 0
	}
}

func normalize(v []float32) {
	var s float64
	for _, x := range v {
		s += float64(x) * float64(x)
	}
	if s == 0 {
		return
	}
	n := float32(1 / math.Sqrt(s))
	for i := range v {
		v[i] *= n
	}
}

func fileHash(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
