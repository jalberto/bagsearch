#!/usr/bin/env python3
"""Trim a sentence-transformers model with a 250k-token XLM-R style vocabulary
(Granite Embedding multilingual, multilingual-e5) to the tokens your languages
use. Granite 107M multilingual has 250,002 tokens, and most of its weight is that
embedding table, so keeping about 50k tokens cuts the model from 107M to about
31M parameters and the Q8 file from 115 MB to about 32 MB. Scores on English
and Spanish questions did not change (see the README).

The tokens to keep come from the 50 000 most frequent words of each language
(scripts/fetch_wordlists.sh) plus every word of your own notes (--corpus), and
never from test questions. Every single-character piece is kept, so any text
still tokenizes; a word that lost its own piece splits into smaller ones.

  trim_vocab.py ibm-granite/granite-embedding-107m-multilingual out/granite-en-es \
      --langs en,es --corpus ~/notes
  scripts/convert_gguf.sh out/granite-en-es          # -> out/granite-en-es-q8_0.gguf
"""
import argparse, glob, json, sys
from pathlib import Path

HERE = Path(__file__).resolve().parent


def texts(langs, wordlists, corpus):
    out = []
    for lang in langs:
        f = wordlists / f"{lang}_50k.txt"
        if not f.exists():
            sys.exit(f"missing {f}: run scripts/fetch_wordlists.sh {lang}, or add your own "
                     f"'word count' list with that name")
        for line in open(f, encoding="utf-8"):
            w = line.split(" ")[0]
            out += [w, " " + w, w.capitalize()]
    if corpus:
        for f in glob.glob(str(Path(corpus).expanduser() / "**/*.md"), recursive=True):
            out.append(open(f, encoding="utf-8", errors="ignore").read())
    return out


def keep_ids(tok_json, all_texts):
    from tokenizers import Tokenizer
    tok = Tokenizer.from_str(json.dumps(tok_json))
    keep = set()
    for t in all_texts:
        keep.update(tok.encode(t, add_special_tokens=True).ids)
    for i, (piece, _) in enumerate(tok_json["model"]["vocab"]):
        if len(piece.lstrip("▁")) <= 1:  # single characters keep every text tokenizable
            keep.add(i)
    keep.update(t["id"] for t in tok_json.get("added_tokens", []))
    return sorted(keep)


def trimmed_tokenizer(tok_json, keep):
    remap = {old: new for new, old in enumerate(keep)}
    tj = json.loads(json.dumps(tok_json))
    tj["model"]["vocab"] = [tok_json["model"]["vocab"][i] for i in keep]
    if tj["model"].get("unk_id") is not None:
        tj["model"]["unk_id"] = remap[tj["model"]["unk_id"]]
    for t in tj.get("added_tokens", []):
        t["id"] = remap[t["id"]]
    pp = tj.get("post_processor") or {}
    for proc in [pp] + pp.get("processors", []):
        for k in ("sep", "cls"):
            if k in proc:
                proc[k][1] = remap[proc[k][1]]
        for st in (proc.get("special_tokens") or {}).values():
            st["ids"] = [remap[i] for i in st["ids"]]
    return tj


def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("model", help="Hugging Face id or a local sentence-transformers folder")
    ap.add_argument("out", help="folder to write the trimmed model to")
    ap.add_argument("--langs", default="en,es", help="comma-separated language codes (default en,es)")
    ap.add_argument("--wordlists", default=str(HERE / "wordlists"), help="folder of <lang>_50k.txt")
    ap.add_argument("--corpus", help="folder of your own .md notes whose words must be kept")
    a = ap.parse_args()

    import torch
    from sentence_transformers import SentenceTransformer

    dst = Path(a.out)
    st = SentenceTransformer(a.model, device="cpu")
    st.save(str(dst))
    tj = json.load(open(dst / "tokenizer.json", encoding="utf-8"))
    keep = keep_ids(tj, texts(a.langs.split(","), Path(a.wordlists), a.corpus))
    new_tj = trimmed_tokenizer(tj, keep)

    st2 = SentenceTransformer(str(dst), device="cpu")
    bert = st2[0].auto_model
    old = bert.embeddings.word_embeddings.weight.data
    emb = torch.nn.Embedding(len(keep), old.shape[1], padding_idx=None)
    emb.weight.data = old[keep].clone()
    bert.embeddings.word_embeddings = emb
    bert.config.vocab_size = len(keep)
    bert.config.pad_token_id = keep.index(1) if 1 in keep else 0  # XLM-R: <pad> is id 1
    st2.save(str(dst))
    json.dump(new_tj, open(dst / "tokenizer.json", "w", encoding="utf-8"), ensure_ascii=False)

    # What llama.cpp's converter (b8121) reads: pooling in the old
    # sentence-transformers format, and "remove extra whitespace" from
    # clean_up_tokenization_spaces. Without them the GGUF has no pooling, or
    # turns each blank line into a token.
    pool = json.load(open(dst / "1_Pooling/config.json"))
    mode = pool.get("pooling_mode", "cls")
    json.dump({"word_embedding_dimension": pool.get("embedding_dimension", bert.config.hidden_size),
               "pooling_mode_cls_token": mode == "cls", "pooling_mode_mean_tokens": mode == "mean",
               "pooling_mode_max_tokens": False, "pooling_mode_mean_sqrt_len_tokens": False,
               "pooling_mode_weightedmean_tokens": False, "pooling_mode_lasttoken": mode == "lasttoken",
               "include_prompt": True}, open(dst / "1_Pooling/config.json", "w"))
    mods = json.load(open(dst / "modules.json"))
    for m in mods:
        m["type"] = "sentence_transformers.models." + m["type"].rsplit(".", 1)[-1]
    json.dump(mods, open(dst / "modules.json", "w"))
    tc = json.load(open(dst / "tokenizer_config.json"))
    tc["clean_up_tokenization_spaces"] = True
    json.dump(tc, open(dst / "tokenizer_config.json", "w"), indent=1)
    for f in dst.glob("sentencepiece.bpe.model"):
        f.unlink()  # the slow tokenizer would bring the full vocabulary back
    print(f"kept {len(keep)} of {len(tj['model']['vocab'])} tokens; "
          f"parameters now {sum(p.numel() for p in bert.parameters()):,}")


if __name__ == "__main__":
    main()
