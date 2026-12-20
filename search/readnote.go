package search

import (
	"errors"
	"fmt"
	"io"
	"os"
)

// maxNoteBytes is the largest note that is read. A note is text a person
// wrote; a bigger file is left out of the index instead of read whole.
const maxNoteBytes = 8 << 20

// maxFrontMatter is the largest YAML header that is parsed. A longer one is
// read as body text, with no fields.
const maxFrontMatter = 64 << 10

var errSkipNote = errors.New("not a note that can be read")

// readNote reads the note rel inside root. The root confines the read: a path
// or a link that leaves the folder fails, even if it changed after the walk
// that found it. A link, a device, a pipe and a file over maxNoteBytes give
// errSkipNote.
func readNote(root *os.Root, rel string) ([]byte, error) {
	if fi, err := root.Lstat(rel); err != nil {
		return nil, err
	} else if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s: %w", rel, errSkipNote)
	}
	f, err := root.Open(rel)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil {
		return nil, err
	} else if !fi.Mode().IsRegular() || fi.Size() > maxNoteBytes {
		return nil, fmt.Errorf("%s: %w", rel, errSkipNote)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxNoteBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxNoteBytes {
		return nil, fmt.Errorf("%s: %w", rel, errSkipNote)
	}
	return data, nil
}

// readNoteIn opens the root of the index for one read.
func (ix *Index) readNoteIn(rel string) ([]byte, error) {
	root, err := os.OpenRoot(ix.Root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return readNote(root, rel)
}
