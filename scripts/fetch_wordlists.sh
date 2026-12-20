#!/bin/sh
# Download the 50 000 most frequent words of each language (hermitdave/
# FrequencyWords, subtitles 2018, CC BY-SA 4.0) into scripts/wordlists/.
#   scripts/fetch_wordlists.sh en es fr
# Languages FrequencyWords lacks: write your own "word count" file named
# <lang>_50k.txt in that folder.
set -eu
here=$(cd "$(dirname "$0")" && pwd)
mkdir -p "$here/wordlists"
[ $# -gt 0 ] || set -- en es
for l in "$@"; do
  curl -fsSL "https://raw.githubusercontent.com/hermitdave/FrequencyWords/master/content/2018/$l/${l}_50k.txt" \
    -o "$here/wordlists/${l}_50k.txt"
  echo "$l: $(wc -l < "$here/wordlists/${l}_50k.txt") words"
done
