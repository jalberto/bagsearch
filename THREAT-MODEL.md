# Threat model: bagsearch
<!-- threat-model-format: 1 -->

DRAFT written by an agent from the source on 2026-12-20. No owner has read it. Entries marked `(assumed)` come from the code and the README, not from a statement by the owners.

## System
- bagsearch indexes a folder of Markdown notes into one SQLite file (FTS5 plus embedding vectors) and searches it by keyword, meaning or both. It is a command (`cmd/bagsearch`) and a Go library (`search`, `setup`) that another program embeds. There is no server and no listening socket.
- Semantic search loads llama.cpp shared libraries at run time with purego and a GGUF model. `setup` downloads both once from GitHub and Hugging Face and checks pinned SHA-256 values.
- The user who runs it owns the notes, the cache folder and the index. It runs with that user's rights, on a developer machine or inside a host program (for example an MCP server that serves a notes repository to AI agents) `(assumed)`.
- Hits (path, title, snippet, heading, line range) go to the caller as text or JSON. A host program may pass them to an AI agent `(assumed)`.
- Does not ship: `*_test.go`, `scripts/` (offline tools to trim a model vocabulary and convert it to GGUF; they run Python, torch and llama.cpp's converter on the user's own machine).

## Principals
- P1 Note author: whoever wrote or changed a `.md` file under `-root`, such as a collaborator in a shared git repository or a sync tool. Controls: file contents (front matter, headings, bytes), file names, symlinks in the tree, file changes during a sync. Trusted for: the text of the notes only. Not trusted to run code, read other files, or change what other notes say.
- P2 Search caller: the person, or the host program and its users, who passes the query words, `-filter` values, `-mode`, `-limit`. Controls: query strings and filter keys and values. Trusted for: reading every note under the root. In an embedding, the end user behind the host may be less trusted than the host `(assumed)`.
- P3 Network and mirror: GitHub release hosting, Hugging Face and their CDNs, and anyone on the path (TLS is the only transport protection). Controls: the bytes of a download. Trusted for: nothing; the pinned SHA-256 decides.
- P4 Local user or process: another account or program that can write to the cache folder (`$BAGSEARCH_CACHE`, `$XDG_CACHE_HOME`, `~/.cache/bagsearch`) or to the index file `(assumed)`. Trusted for: nothing.
- P5 Operator: the user who runs the command or the embedding program. Controls: `-root`, `-db`, `-model` (a path to any GGUF file), `BAGSEARCH_*` environment variables, the paths in `search.Config`. Trusted for: everything the process can do.

## Assets
- A1 Code execution as the user: the libraries in `lib/` and `lib-vulkan/` are loaded into the process and run native code.
- A2 Files outside the notes root: a note must never put another file of the host into the index or into a hit.
- A3 Integrity of the index: hits and filters must reflect the notes; a note must not change another note's rows.
- A4 Availability of the process that calls it: a sync or a search must not crash or hang the host program because of a note.
- A5 The AI agent or the user that reads the hits: snippet and title text is note content, not an instruction.

## Wanted
- W1 A way for P3 or P4 to make the process load a native library or a model that is not the pinned release. Where: S1, S2. Why: library load is code execution (A1).
- W2 A way for P1 to get a file outside `-root` indexed, read or overwritten (a symlink, a path trick, a race between the walk and the read). Where: S3. Why: it breaks A2.
- W3 A way for P2 or P1 to run SQL or FTS5 syntax of their choosing through a query or a filter. Where: S4. Why: query strings reach `MATCH` and filters reach `WHERE`.
- W4 A note, or a model file, that crashes or hangs the process (tokenizer, decoder, chunker, front-matter parser). Where: S3, S5. Why: the library tokenizes and decodes untrusted text in native code (A4).
- W5 An archive entry or a download path that writes outside the target folder, or leaves a half-written or unverified file in place that a later run trusts. Where: S1. Why: `Ensure` treats the existence of `lib/` or the model file as proof that it was verified.

## Not wanted
(none stated by the owners; add an entry only when an owner closes a report as not actionable)

## Validation
- V1 A finding names the principal (P1 to P5), the input it controls, the function path to the sink, and the asset (A1 to A5) it breaks.
- V2 Run `go test ./...`. It needs no network and no model: a fake server serves the downloads (`setup/setup_test.go`). A finding in `setup` should be shown as a test there; a finding in `search` as a test in `search/*_test.go` with the note files it needs.
- V3 A finding that needs write access to the cache folder or to the index counts only if it shows a way for P1 or P3 to get that access, or says plainly that it is a P4 finding `(assumed)`.
- V4 A report about an AI agent that follows text in a note belongs to the host program unless the code adds text of its own to the hit.

## Surfaces
### S1 Download and install of libraries and model
- paths: `setup/setup.go`, `setup/lock_unix.go`, `setup/lock_other.go`
- reached by: P3 (bytes), P4 (cache folder), P5 (`-model`, `BAGSEARCH_CACHE`)
- input: the HTTP body of the release archive and the model; the tar entries inside the archive; the cache path.
- invariants:
  - I1 A downloaded file or archive is used only when its SHA-256 equals the pinned value; otherwise nothing is moved into place. Enforced: `setup/setup.go` `downloadFile`, `downloadLibs`.
  - I2 Archive extraction writes only regular files and links whose names match `^lib.*\.(so|dylib)(\.|$)`, flat in the target folder, under the base name of the entry. A link target must be a bare file name that does not start with a dot. Enforced: `setup/setup.go` `extractLibs`, `libName`.
  - I3 Libraries are extracted into a new temporary folder and renamed to `lib/` or `lib-vulkan/` only after extraction succeeds. Enforced: `setup/setup.go` `downloadLibs`.
  - I4 One process downloads at a time. Enforced: `internal/lock/lock_unix.go` `File`.
- sinks: `os.Rename` into the cache; `os.Symlink`; `os.OpenFile` with mode 0755; the later `llama.Load` of those files.
- note: `Ensure`/`Config` test only that `lib/` and the model file exist, not their hash, on later runs. The pinned hash protects the download, not the files at rest.

### S2 Native library and model loading
- paths: `search/embed.go`, `search/store.go`
- reached by: P5 (`-model`, `Config.CPULib`, `Config.GPULib`), P4 (files in those folders)
- input: a GGUF model file; the folders that hold llama.cpp libraries.
- invariants:
  - I5 The libraries are loaded from the folders named in `Config`, one folder per process. Enforced: `search/embed.go` `load`.
  - I6 No text longer than the model's context is decoded: each text is cut to `nCtxTrain` tokens, at most 2048, and the batch is sized to hold it. Enforced: `search/embed.go` `embed`, `NewEmbedder`.
- sinks: `llama.Load`, `llama.ModelLoadFromFile`, `llama.Decode` (native code parsing a model file and running it).
- note: a model given by path is not hash-checked; only the named default model is.

### S3 Notes tree walk and read
- paths: `search/sync.go`, `search/walk.go`, `search/gitignore.go`, `search/note.go`, `search/chunk.go`, `search/sentences.go`
- reached by: P1
- input: file names and bytes under `-root`; `.gitignore` patterns there and above it in the same repository; the tree while the sync runs.
- invariants:
  - I7 Only regular files whose name ends in `.md` are indexed; symlinks, devices and `._*` files are skipped; directories that start with a dot are skipped; files and directories that a `.gitignore` file ignores are skipped, also when git tracks them. The `.gitignore` files that count are those under `-root` and, when `-root` is in a git repository, those above it up to the top of that repository, unless they ignore `-root` itself. `-exclude` and `-tracked` only take files away. Enforced: `search/walk.go` `notePaths` (`d.Type().IsRegular()`, `filepath.SkipDir`), `search/gitignore.go` `ignored`.
  - I8 A file that is not valid UTF-8 or holds a NUL byte is not indexed, because the tokenizer takes a C string. Enforced: `search/sync.go` `isText`.
  - I9 All writes to SQLite go through one writer; a note's vectors are written in one transaction. Enforced: `search/sync.go` `syncText`, `writeVectors`; `search/store.go` `Open` (`SetMaxOpenConns(1)`).
- sinks: `os.ReadFile(filepath.Join(ix.Root, rel))` (twice: in `syncText` and in `embedPending`); the tokenizer and the chunker on note text.
- note: with `-tracked`, `git ls-files` runs in `-root`, with `core.fsmonitor` off because a repo's own config can name a command there. Enforced: `search/walk.go` `tracked`.
- note: the walk records a path as regular, and the file is opened later by name; a swap to a symlink in between is not checked.
- note: a `.gitignore` above `-root` is read for its patterns only, never indexed. One that is a symlink or over 64 KiB is skipped, so what it ignores is indexed. Patterns run as Go regular expressions, in linear time.

### S4 Query and filter handling
- paths: `search/search.go`, `search/fields.go`, `search/candidates.go`, `search/rank.go`, `search/vectors.go`
- reached by: P2
- input: query words; `-filter` strings (key, operator, values); `-mode`, `-limit`.
- invariants:
  - I10 A query reaches FTS5 `MATCH` only as double-quoted terms of letters, digits and underscore, joined by `OR`. Enforced: `search/search.go` `ftsQuery`, `idQuery`, `word`.
  - I11 Filter keys and values reach SQL only as bound parameters; only the operator comes from a fixed set, and an unknown operator is an error. Enforced: `search/fields.go` `where`.
  - I12 A numeric filter value must parse as a number. Enforced: `search/fields.go` `where` (`strconv.ParseFloat`).
- sinks: `ix.db.Query` with `MATCH ?` and a built `WHERE` string.

### S5 Front-matter parser
- paths: `search/fields.go`, `search/note.go`
- reached by: P1
- input: the YAML header of each note.
- invariants:
  - I13 A malformed or hostile header does not stop the sync or write a field of another note; fields are inserted under the note's own `doc_id`. Enforced: `search/sync.go` `putDoc`.
- sinks: `gopkg.in/yaml.v3` decoding of untrusted YAML (aliases, deep nesting, large documents).

### S6 Command line and environment
- paths: `cmd/bagsearch/main.go`, `cmd/bagsearch/several.go`
- reached by: P5
- input: flags, `BAGSEARCH_MODEL`, `BAGSEARCH_DEVICE`, `BAGSEARCH_CACHE`, `BAGSEARCH_LLAMA_DEBUG`, `XDG_CACHE_HOME`.
- invariants:
  - I14 `search` and `list` never download and never change the index, unless the caller passes `-sync` to `search`; only `setup`, `sync` and `-sync search` call `setup.Ensure`. Enforced: `cmd/bagsearch/main.go` `main`.
  - I15 The default index file is named from the SHA-256 of the absolute root, one per root. Enforced: `cmd/bagsearch/main.go` `defaultDB`.
- sinks: `os.MkdirAll` with 0755 on the cache and index folders.

### S7 Model preparation scripts (offline tooling)
- paths: `scripts/*.sh`, `scripts/trim_vocab.py`
- reached by: P5
- input: a Hugging Face model name or folder; word lists fetched over HTTPS from raw.githubusercontent.com; a llama.cpp checkout.
- invariants:
  - I16 These scripts are never run by the command or the library. Enforced: no call from `*.go` files.
- sinks: Python loading of model files, `curl` of word lists with no checksum.

## Global invariants
- G1 No path outside the cache folder, the index file with the files SQLite and the sync lock put beside it, and the notes root is written by the command. Enforced: `setup/setup.go` `Dir`, `downloadFile`, `downloadLibs`; `search/store.go` `Open`.
- G2 Note text is returned as data in `Hit` fields; the code adds no instruction text to it. Enforced: `search/search.go` `Hit`, `cmd/bagsearch/main.go` `show`.
