package search

import (
	"reflect"
	"sort"
	"testing"
)

func paths(hits []Hit) []string {
	var p []string
	for _, h := range hits {
		p = append(p, h.Path)
	}
	return p
}

func TestFieldsOfAFrontmatter(t *testing.T) {
	rows := Fields("---\ntitle: \"A: b\"\nstatus: current\ntags: [x, y]\nlinks:\n  - \"[[one]]\"\n  - two\nnested:\n  k: v\ncost: 2.5\ndue: 2026-12-19\nempty:\n---\nbody\n")
	got := map[string][]string{}
	for _, r := range rows {
		got[r.Key] = append(got[r.Key], r.Value)
	}
	want := map[string][]string{"title": {"A: b"}, "status": {"current"}, "tags": {"x", "y"}, "links": {"one", "two"}, "cost": {"2.5"}, "due": {"2026-12-19"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v want %v", got, want)
	}
	if Fields("no frontmatter") != nil || Fields("---\n: [\n---\n") != nil {
		t.Error("a note with no readable frontmatter has fields")
	}
}

func TestParseFilters(t *testing.T) {
	fs, err := ParseFilters([]string{"type=decision", "status=current", "status=draft", "due>=2026-12-01", "owner?", "tag!=x"})
	want := []Filter{{"type", "=", []string{"decision"}}, {"status", "=", []string{"current", "draft"}}, {"due", ">=", []string{"2026-12-01"}}, {"owner", "?", nil}, {"tag", "!=", []string{"x"}}}
	if err != nil || !reflect.DeepEqual(fs, want) {
		t.Errorf("got %+v %v", fs, err)
	}
	for _, bad := range []string{"", "=x", "a b=c", "a=", "plain"} {
		if _, err := ParseFilter(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
}

func TestFiltersKeepOnlyMatchingNotes(t *testing.T) {
	root := t.TempDir()
	write(t, root, "d1.md", "---\ntitle: Old\ntype: decision\nstatus: deprecated\ndecided_on: 2026-11-01\n---\nquagga policy\n")
	write(t, root, "d2.md", "---\ntitle: New\ntype: decision\nstatus: current\ndecided_on: 2026-12-10\ntags: [a, b]\n---\nquagga policy\n")
	write(t, root, "t1.md", "---\ntitle: Task\ntype: task\nstatus: current\ntime: 9\n---\nquagga policy\n")
	write(t, root, "t2.md", "---\ntitle: Big task\ntype: task\nstatus: todo\ntime: 10\n---\nquagga policy\n")
	write(t, root, "n.md", "# Plain\n\nquagga policy\n")
	ix := open(t, root, t.TempDir()+"/x.sqlite")
	ix.FieldTypes = map[string]string{"time": "number"}
	if _, err := ix.Sync(); err != nil {
		t.Fatal(err)
	}
	search := func(f ...string) []string {
		fs, err := ParseFilters(f)
		if err != nil {
			t.Fatal(err)
		}
		hits, err := ix.SearchFiltered("quagga", ModeKeyword, 10, fs)
		if err != nil {
			t.Fatal(err)
		}
		p := paths(hits)
		sortStrings(p)
		return p
	}
	for _, c := range []struct {
		f    []string
		want []string
	}{
		{nil, []string{"d1.md", "d2.md", "n.md", "t1.md", "t2.md"}},
		{[]string{"type=decision", "status=current"}, []string{"d2.md"}},
		{[]string{"status=current", "status=todo"}, []string{"d2.md", "t1.md", "t2.md"}},
		{[]string{"status!=current"}, []string{"d1.md", "t2.md"}},
		{[]string{"tags=b"}, []string{"d2.md"}},
		{[]string{"decided_on>=2026-12-01"}, []string{"d2.md"}},
		{[]string{"decided_on<2026-12-01"}, []string{"d1.md"}},
		{[]string{"time>=10"}, []string{"t2.md"}}, // a number: 9 < 10, which text order would get wrong
		{[]string{"time?"}, []string{"t1.md", "t2.md"}},
		{[]string{"type=task", "time<10"}, []string{"t1.md"}},
	} {
		if got := search(c.f...); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%v: got %v want %v", c.f, got, c.want)
		}
	}
	if miss, _ := ix.Missing([]Filter{{Key: "status", Op: "="}, {Key: "nope", Op: "?"}}); !reflect.DeepEqual(miss, []string{"nope"}) {
		t.Errorf("missing %v", miss)
	}
	if _, err := ix.SearchFiltered("quagga", ModeKeyword, 10, []Filter{{"time", ">", []string{"x"}}}); err == nil {
		t.Error("a number filter took text")
	}

	// A change of a note changes its fields; a removed note leaves none.
	write(t, root, "d1.md", "---\ntitle: Old\ntype: decision\nstatus: current\n---\nquagga policy\n")
	ix.Sync()
	if got := search("type=decision", "status=current"); !reflect.DeepEqual(got, []string{"d1.md", "d2.md"}) {
		t.Errorf("after the change: %v", got)
	}
	fi, err := ix.ListFields("", 5)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]FieldInfo{}
	for _, f := range fi {
		byName[f.Name] = f
	}
	if s := byName["status"]; s.Notes != 4 || s.Distinct != 2 || s.Values[0] != (ValueCount{"current", 3}) {
		t.Errorf("status: %+v", s)
	}
	if d := byName["decided_on"]; d.Notes != 1 || len(d.Values) != 1 {
		t.Errorf("decided_on: %+v", d) //
	}
}

func sortStrings(s []string) { sort.Strings(s) }
