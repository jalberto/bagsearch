package search

import "strings"

// inFolder adds the condition of Folder to where, which already starts with
// its keyword or is empty. A range, not LIKE, so no character of the name is a pattern.
func (ix *Index) inFolder(keyword, where string, wargs []any) (string, []any) {
	dir := strings.Trim(ix.Folder, "/")
	if dir == "" {
		return where, wargs
	}
	if where != "" {
		keyword = " AND "
	}
	// "0" is the byte after "/", so the range holds the paths below dir and no other.
	return where + keyword + "d.path >= ? AND d.path < ?", append(wargs[:len(wargs):len(wargs)], dir+"/", dir+"0")
}
