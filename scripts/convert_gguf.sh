#!/bin/sh
# Turn a trimmed sentence-transformers folder into a Q8_0 GGUF file.
#   scripts/convert_gguf.sh out/granite-en-es [llama.cpp checkout]
# Needs a llama.cpp checkout of release b8121 (the one the libraries are
# pinned to): git clone --branch b8121 --depth 1 https://github.com/ggml-org/llama.cpp
# and its converter's Python requirements (pip install -r requirements.txt
# there). Output: <folder>-q8_0.gguf next to the folder.
set -eu
model=${1:?usage: convert_gguf.sh MODEL_FOLDER [LLAMA_CPP_CHECKOUT]}
llama=${2:-${LLAMA_CPP:-llama.cpp}}
[ -f "$llama/convert_hf_to_gguf.py" ] || { echo "no $llama/convert_hf_to_gguf.py: clone llama.cpp b8121 there, or pass its path" >&2; exit 1; }
out="${model%/}-q8_0.gguf"
${PYTHON:-python3} "$llama/convert_hf_to_gguf.py" "$model" --outtype q8_0 --outfile "$out"
echo "$out"
echo "use it:  bagsearch -model $(cd "$(dirname "$out")" && pwd)/$(basename "$out") sync"
sha256sum "$out" 2>/dev/null || shasum -a 256 "$out"
