# bagsearch

Search a folder of Markdown notes by keywords, by meaning, or both. One SQLite
file per folder, a small embedding model run on the CPU (or a GPU) through
llama.cpp, no server, no cgo. Use it as a command, or as a Go package inside
your own program.

- **Keyword search**: SQLite FTS5, any word may match (so a full question finds notes).
- **Semantic search**: [Granite Embedding 107M multilingual](https://huggingface.co/ibm-granite/granite-embedding-107m-multilingual)
  (Apache 2.0, 100+ languages), downloaded on first use.
- **Hybrid** (default): both, merged by score: the cosine plus a small share for the keywords. Hits are sections with line ranges.
- **Front-matter filters**: `status=todo`, `type!=note`, over the YAML header of each note.
- **The index is derived**: delete it and the next `sync` rebuilds it from the notes.

## Stand alone

```sh
go install github.com/jalberto/bagsearch/cmd/bagsearch@latest

bagsearch -root ~/notes sync          # first run downloads the model and libraries (about 135 MB)
bagsearch -root ~/notes search how do we deploy
bagsearch -root ~/notes -sync search how do we deploy   # sync first, then search
bagsearch -root ~/notes -filter status=todo -filter type=task list
bagsearch -root ~/notes -json -mode semantic search "¿cómo se despliega?"
```

`sync` indexes what changed since the last run, so run it again after you edit
notes. `search` never downloads anything and never changes the index, unless you
put `-sync` before it.

`-sync search` does what `sync` and then `search` do, downloads included. The
sync's messages go to stderr, so stdout holds only the hits. If the sync fails,
there is no search and the exit code is 1. If another sync is embedding
notes, it waits for that sync to finish, so no note is embedded twice. It fails
when the index stays locked for writing for two minutes. With nothing changed it
still reads and hashes every note and the model file: about 0.1 s for 483 notes
(measured).

Notes that a `.gitignore` ignores are left out, also when git tracks them or the
folder is not a git repository. Inside a repository, the `.gitignore` files above
`-root` count too, unless they ignore `-root` itself. `.git/info/exclude` and your
global ignore file are not read.

Repeat `-root` to `sync` or `search` several folders in one run:

```sh
bagsearch -root ~/code/api -root ~/code/web -tracked -exclude test/ -sync search how do we deploy
```

The hits come in one ranking, with full paths. The question is embedded once, so
26 repositories (about 700 notes) take 1.1 s with `-sync` when nothing changed
(measured). A folder that fails is named on stderr and the others still answer.
`-db`, `-filter`, `list` and `where` take one folder only.

`-exclude` leaves out the notes that a `.gitignore` pattern matches, and `-tracked`
the notes that git does not track. Both act on a sync: a sync without them puts
those notes back.

Commands: `setup` (download only), `sync`, `search`, `list` (every note that
passes the filters), `where` (index, model and cache paths). Flags: `-root`,
`-db`, `-model`, `-mode keyword|semantic|hybrid`, `-limit`, `-filter`, `-json`,
`-sync` (`search` only), `-exclude`, `-tracked`, `-device auto|cpu|gpu`, `-workers`. Run `bagsearch -h` for all.

Files live in `$BAGSEARCH_CACHE`, else `$XDG_CACHE_HOME/bagsearch`, else
`~/.cache/bagsearch`:

| Folder | Holds | Size |
| --- | --- | --- |
| `models/` | the embedding model | 115 MB (default) or about 32 MB (trimmed) |
| `lib/` | llama.cpp CPU libraries, release b8121 | 20 MB |
| `lib-vulkan/` | Vulkan libraries, fetched only when a GPU is found (`bagsearch -no-gpu setup` skips them) | 74 MB |
| `index/` | one SQLite file per `-root` | about 4 MB per 350 notes |

Every download is checked against a SHA-256 written in `setup/setup.go`; a
file with another hash is deleted. Linux x86-64 and macOS (arm64, x86-64) have
pinned libraries; elsewhere copy a llama.cpp b8121 build into `lib/`.

Keyword search only, no download: `-model none`.

## Agent skill (optional)

[`skills/bagsearch/SKILL.md`](skills/bagsearch/SKILL.md) teaches an AI agent to
use the command. Nothing loads it by itself: copy the folder to where your agent
reads skills, for Claude Code:

```sh
git clone --depth 1 https://github.com/jalberto/bagsearch.git
mkdir -p ~/.claude/skills && cp -r bagsearch/skills/bagsearch ~/.claude/skills/
```

## Embedded in another project

Go 1.27 or later. The import is the library; there is no daemon.

```go
import (
	"github.com/jalberto/bagsearch/search"
	"github.com/jalberto/bagsearch/setup"
)

ix, err := search.Open("/var/lib/myapp/notes.sqlite", "/path/to/notes")
if err != nil { return err }
defer ix.Close()

// Optional: fetch the model and libraries once, at install or first run.
// Skip it, and put your own files in place, if your program must not download.
_ = setup.Ensure(ctx, setup.Options{})

ix.Cfg = setup.Config("", 0) // nil when the files are missing: keywords only
if _, err := ix.Sync(); err != nil { return err }

hits, err := ix.Search("how do we deploy", search.ModeHybrid, 10)
// hits[i]: Path, Title, Score, Heading, From, To (lines), Snippet
```

Things to know when you embed it:

- **One writer per index file.** `Sync` takes a write lock (SQLite WAL), so a
  second `Sync` on the same file waits. A lock file beside the index keeps two
  syncs from embedding the same notes (not on Windows). Searches run while a sync runs.
- **Where files live is yours to choose.** `setup.Dir()` is only the default.
  Build `search.Config{Model, CPULib, GPULib, Device, Workers}` yourself to
  point at a model and libraries you ship.
- **No cgo.** SQLite is `modernc.org/sqlite`; llama.cpp is loaded at run time
  with `purego` (through [yzma](https://github.com/hybridgroup/yzma) 1.10.0).
  `CGO_ENABLED=0 go build` works. The llama.cpp libraries must be on disk at
  run time.
- **Memory**: about 80 MB per search process with the trimmed model, 320 MB
  with the full one (see the table below).
- **Without Go**: call the binary and read `-json` output.
- **Other helpers**: `ix.List(filters)`, `ix.ListFields`, `ix.Near` and
  `ix.Pairs` (similar notes, by vectors), `ix.Eval` (score a set of questions).
  Read their doc comments in `search/`.

## The model: full by default, trimmed if you want it small

The default is the unmodified Granite 107M multilingual, Q8_0, as converted by
Bartowski. It works in any language Granite covers. Most of its 107M parameters
are a 250 000-token vocabulary table. If your notes use a few languages, cut
the table down:

```sh
pip install -r scripts/requirements.txt
scripts/fetch_wordlists.sh en es                 # frequent words of each language
python scripts/trim_vocab.py ibm-granite/granite-embedding-107m-multilingual out/granite-en-es \
    --langs en,es --corpus ~/notes               # --corpus: keep every word of your own notes
git clone --branch b8121 --depth 1 https://github.com/ggml-org/llama.cpp
scripts/convert_gguf.sh out/granite-en-es llama.cpp   # -> out/granite-en-es-q8_0.gguf
bagsearch -model out/granite-en-es-q8_0.gguf -root ~/notes sync
```

`convert_gguf.sh` needs llama.cpp's own converter requirements installed
(`pip install -r llama.cpp/requirements.txt`); set `PYTHON` to pick the
interpreter. Rebuild the index after you change model: the vectors of one model
mean nothing to another (`bagsearch` re-embeds when the model changes).

Run on English and Spanish with a corpus of 313 notes, the script kept 47 804
of 250 002 tokens and left 29 M parameters and a 31.5 MB file (measured).

| Model | File | Right note in top 10, of 50 (English / Spanish / Irish) | RAM during a search |
| --- | --- | --- | --- |
| Granite multilingual, full (default) | 115 MB | 43 / 43 / 19 | 322 MB |
| trimmed to en, es, ga | 33 MB | 43 / 43 / 19 | 127 MB |
| trimmed to en, es | 31.5 MB | 43 / 43 / 11 | 125 MB |

A trimmed model keeps the full model's scores on the languages you kept and
loses the ones you cut (Irish fell from 19 to 11 when it was cut). Keep a
language if you might search in it. A word that lost its own token still works:
it splits into smaller pieces.

A trimmed English and Spanish build (31.5 MB, the row "trimmed to en, es" above)
is published with this repository: `bagsearch -model granite-en-es sync`
downloads it. Any other GGUF embedding model works with `-model path/to/model.gguf`. Some
want a prefix on queries or chunks; the library takes `QueryPrefix` and
`DocPrefix` in `search.Config`.

## Compared with PicoQMD

[PicoQMD](https://github.com/alt-seneca/picoqmd) (0.8.2) is the Go search
server this code replaced in the project it came from. Both were measured on
one machine (a Strix Halo with a Radeon 8060S, Vulkan) over a frozen copy of
313 Markdown notes with 50 questions in English and Spanish. "Found" is the
number of the 50 questions with a right note in the top 10. The own-search
figures come from a prototype of this code; the code in this repository is the
same search, so they should hold (inferred, not rerun here).

| | PicoQMD | bagsearch |
| --- | --- | --- |
| Keywords only, full English questions | 2 of 50 (every word must match) | 38 of 50 (any word may match) |
| Hybrid, English | 45 (EmbeddingGemma 300M) | 45 (Granite) |
| Hybrid, Spanish | 43 | 43 |
| MRR of the hybrid, English (1 = first hit always right) | 0.58 | 0.65 |
| Reranked "deep" mode, English | 46 (a 0.6B reranker, extra model) | no reranker; rescoring by cosine finds 46 |
| Memory while searching | 449 MB + 671 MB GPU | 78 to 94 MB with the trimmed model, no GPU; 320 MB with the full one |
| Time per query | 0.44 s hybrid, 1.8 s deep | 0.10 to 0.15 s |
| Full index of the 313 notes | 29 s on the GPU | 3.9 s on the GPU, 11.8 s on the CPU, 0.1 s keywords only |
| Models to download | 1.8 GB (embedding, reranker, query expansion) | 115 MB, or about 32 MB trimmed |
| Binary | 17.4 MB | 7.5 MB |
| Notes longer than the model's context | crashes on chunks over 512 tokens | cuts each chunk to the model's context |
| Front-matter filters, line ranges, similar-note search | no | yes |
| Runs as | a server process | a command or a library; no server |
| Model of its own choice | no setting for the model in 0.8.2 | any GGUF embedding model |

Choose PicoQMD if you want its query expansion and reranking models and can
spend 1 to 3 GB. Choose bagsearch if you want the same hybrid quality with a
fraction of the memory and disk, a Go library, or filters over front matter.
The default full-model memory figure is higher than the trimmed one, because the
vocabulary table is loaded: trim if memory matters.

What bagsearch does not have: PicoQMD's reranker. Follow-up work such as a cross-encoder reranker (0.5 to 0.8 GB more
memory, 19 to 23 of 24 across two folders against 18 for cosine rescoring) was
measured and left out.

## How it was made

This code was written with AI assistance: Claude (Anthropic) wrote most of it,
working from requests, reviews and measurements by me. It began as the search
of mathom, a personal experiment in keeping notes, tasks and decisions as
Markdown in git repositories that people and AI agents work in together. This
repository is that search split out so it can be used on its own. The history
of `search/` is kept from there.

Treat it as an experiment: the tests pass and the numbers above were measured,
but it has had one user and one set of notes. Read the code before you rely on
it, and open an issue if something is wrong.

## Tests

```sh
go test ./...        # no network, no model: a fake server serves the downloads
```

## Licence

MIT, see LICENSE. The default model is IBM's, Apache 2.0; the word lists the
trim script downloads are hermitdave/FrequencyWords, CC BY-SA 4.0. llama.cpp is MIT.
