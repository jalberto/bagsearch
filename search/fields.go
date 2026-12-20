package search

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

// Nothing in this file names a field of any bag. Every frontmatter key of a
// note is stored; a filter names a key, and the bag decides what exists.

// FieldRow is one value of one frontmatter key of a note.
type FieldRow struct {
	Key, Value string
	Num        *float64 // the value as a number, when it is one
}

// Fields reads the top-level frontmatter keys of a note. A list gives one row
// per item, a link [[x]] is stored as x, and a nested value is skipped. A
// note whose frontmatter is not YAML has no fields.
func Fields(text string) []FieldRow {
	if !strings.HasPrefix(text, "---\n") {
		return nil
	}
	end := strings.Index(text[4:], "\n---")
	if end < 0 || end > maxFrontMatter {
		return nil
	}
	var doc yaml.Node
	if yaml.Unmarshal([]byte(text[4:4+end]), &doc) != nil || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil
	}
	var rows []FieldRow
	m := doc.Content[0]
	for i := 0; i+1 < len(m.Content); i += 2 {
		key, v := m.Content[i].Value, m.Content[i+1]
		switch v.Kind {
		case yaml.ScalarNode:
			rows = addRow(rows, key, v.Value)
		case yaml.SequenceNode:
			for _, item := range v.Content {
				if item.Kind == yaml.ScalarNode {
					rows = addRow(rows, key, item.Value)
				}
			}
		}
	}
	return rows
}

var link = regexp.MustCompile(`^\[\[(.+)\]\]$`)

func addRow(rows []FieldRow, key, value string) []FieldRow {
	value = strings.TrimSpace(value)
	if m := link.FindStringSubmatch(value); m != nil {
		value = m[1]
	}
	if value == "" {
		return rows
	}
	r := FieldRow{Key: key, Value: value}
	if n, err := strconv.ParseFloat(value, 64); err == nil {
		r.Num = &n
	}
	return append(rows, r)
}

// A Filter keeps the notes that have a value of Key that passes Op against
// one of Values. Ops: = (one of the values), != (the key is there and none of
// the values), >, >=, <, <=, and ? (the key is there).
type Filter struct {
	Key, Op string
	Values  []string
}

var filterKey = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// ParseFilter reads key=value, key!=value, key>=value, key<value or key?.
func ParseFilter(s string) (Filter, error) {
	if k, ok := strings.CutSuffix(s, "?"); ok && filterKey.MatchString(k) {
		return Filter{Key: k, Op: "?"}, nil
	}
	i := strings.IndexAny(s, "=!<>")
	if i <= 0 || !filterKey.MatchString(s[:i]) {
		return Filter{}, fmt.Errorf("filter %q: write key=value, key!=value, key>=value, key<value or key?", s)
	}
	for _, op := range []string{"!=", ">=", "<=", "=", ">", "<"} {
		if v, ok := strings.CutPrefix(s[i:], op); ok {
			if v == "" {
				return Filter{}, fmt.Errorf("filter %q has no value", s)
			}
			return Filter{Key: s[:i], Op: op, Values: []string{v}}, nil
		}
	}
	return Filter{}, fmt.Errorf("filter %q: write key=value, key!=value, key>=value, key<value or key?", s)
}

// ParseFilters reads several filters and merges those with one key and one
// of =, != into one, so that several values for a key are alternatives.
func ParseFilters(in []string) ([]Filter, error) {
	var out []Filter
	for _, s := range in {
		f, err := ParseFilter(s)
		if err != nil {
			return nil, err
		}
		merged := false
		if f.Op == "=" || f.Op == "!=" {
			for i := range out {
				if out[i].Key == f.Key && out[i].Op == f.Op {
					out[i].Values = append(out[i].Values, f.Values...)
					merged = true
				}
			}
		}
		if !merged {
			out = append(out, f)
		}
	}
	return out, nil
}

// Missing says which keys of the filters no note of this bag has.
func (ix *Index) Missing(fs []Filter) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, f := range fs {
		if seen[f.Key] {
			continue
		}
		seen[f.Key] = true
		var n int
		if err := ix.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM fields WHERE key=?)`, f.Key).Scan(&n); err != nil {
			return nil, err
		}
		if n == 0 {
			out = append(out, f.Key)
		}
	}
	return out, nil
}

// where makes the SQL condition on docs d (alias d) that the filters mean,
// to put in front of the keyword search and the vector scan. A key that
// FieldTypes calls a number compares as one; anything else as text, which
// also orders dates written as 2026-12-19.
func (ix *Index) where(fs []Filter) (string, []any, error) {
	var conds []string
	var args []any
	for _, f := range fs {
		has := `EXISTS (SELECT 1 FROM fields f WHERE f.doc_id=d.id AND f.key=?`
		col, numeric := "f.value", ix.FieldTypes[f.Key] == "number"
		if numeric {
			col = "f.num"
		}
		vals := make([]any, len(f.Values))
		for i, v := range f.Values {
			vals[i] = any(v)
			if numeric {
				n, err := strconv.ParseFloat(v, 64)
				if err != nil {
					return "", nil, fmt.Errorf("filter %s: %q is not a number", f.Key, v)
				}
				vals[i] = n
			}
		}
		marks := strings.TrimSuffix(strings.Repeat("?,", len(vals)), ",")
		switch f.Op {
		case "?":
			conds = append(conds, has+`)`)
			args = append(args, f.Key)
		case "=":
			conds = append(conds, has+` AND `+col+` IN (`+marks+`))`)
			args = append(append(args, f.Key), vals...)
		case "!=":
			conds = append(conds, has+`) AND NOT `+has+` AND `+col+` IN (`+marks+`))`)
			args = append(append(args, f.Key, f.Key), vals...)
		case ">", ">=", "<", "<=":
			conds = append(conds, has+` AND `+col+f.Op+`?)`)
			args = append(args, f.Key, vals[0])
		default:
			return "", nil, fmt.Errorf("filter %s: unknown operator %q", f.Key, f.Op)
		}
	}
	return strings.Join(conds, " AND "), args, nil
}

// FieldInfo describes one key in a bag: how many notes have it, and its
// values with their counts when there are few of them.
type FieldInfo struct {
	Name     string       `json:"name"`
	Notes    int          `json:"notes"`
	Distinct int          `json:"distinct"`
	Values   []ValueCount `json:"values,omitempty"`
}

// ValueCount is a value and the number of notes that have it.
type ValueCount struct {
	Value string `json:"value"`
	Notes int    `json:"notes"`
}

// ListFields returns every key of the bag, with its values when it has at
// most maxValues of them (all of them for the one key named in only).
func (ix *Index) ListFields(only string, maxValues int) ([]FieldInfo, error) {
	// The connection is one, so the first query ends before the second starts.
	notes, err := ix.fieldNotes()
	if err != nil {
		return nil, err
	}
	rows, err := ix.db.Query(`SELECT key, value, COUNT(DISTINCT doc_id) FROM fields GROUP BY key, value ORDER BY key, 3 DESC, value`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	by := map[string]*FieldInfo{}
	var order []string
	for rows.Next() {
		var k, v string
		var n int
		if err := rows.Scan(&k, &v, &n); err != nil {
			return nil, err
		}
		fi := by[k]
		if fi == nil {
			fi = &FieldInfo{Name: k, Notes: notes[k]}
			by[k] = fi
			order = append(order, k)
		}
		fi.Distinct++
		if only == k || (only == "" && fi.Distinct <= maxValues) {
			fi.Values = append(fi.Values, ValueCount{v, n})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sort.Strings(order)
	var out []FieldInfo
	for _, k := range order {
		fi := by[k]
		if only == "" && fi.Distinct > maxValues {
			fi.Values = nil
		}
		if only == "" || only == k {
			out = append(out, *fi)
		}
	}
	return out, nil
}

func (ix *Index) fieldNotes() (map[string]int, error) {
	rows, err := ix.db.Query(`SELECT key, COUNT(DISTINCT doc_id) FROM fields GROUP BY key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var k string
		var n int
		if err := rows.Scan(&k, &n); err != nil {
			return nil, err
		}
		out[k] = n
	}
	return out, rows.Err()
}
