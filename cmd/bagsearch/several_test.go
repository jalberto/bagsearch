package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSeveralFolders(t *testing.T) {
	if a := os.Getenv("BAGSEARCH_TEST_ARGS"); a != "" {
		os.Args = strings.Fields("bagsearch -model none " + a)
		main()
		os.Exit(0)
	}
	dir, cache := t.TempDir(), t.TempDir()
	t.Chdir(dir)
	for p, text := range map[string]string{
		"one/a.md": "# Deploy", "two/b.md": "# Deploy", "two/test/c.md": "# Deploy", "two/docs/test.md": "# Deploy"} {
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(text), 0o644)
	}
	for _, a := range []string{"init -q two", "-C two add b.md"} {
		if out, err := exec.Command("git", strings.Fields(a)...).CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v: %s", a, err, out)
		}
	}
	for _, c := range []struct{ args, want, warn string }{
		{"-root one -root two search deploy", "", "nothing is indexed for " + dir + "/one"},
		{"-root one -root two -exclude test/ -sync search deploy", "one/a.md two/b.md two/docs/test.md", ""},
		{"-root one -root two -limit 1 search deploy", "two/b.md", ""},
		{"-root gone -root two search deploy", "two/b.md two/docs/test.md", "gone: "},
		{"-root two -sync search deploy", "b.md docs/test.md test/c.md", ""},
		{"-root two -tracked -sync search deploy", "b.md", ""},
		{"-root one -root two -tracked -sync search deploy", "one/a.md two/b.md", "one: list the notes"},
		{"-root gone -root gone2 search deploy", "exit status 1", "no folder of 2"},
		{"-root one -root two list", "exit status 2", ""},
	} {
		cmd := exec.Command(os.Args[0], "-test.run", "^"+t.Name()+"$")
		cmd.Env = append(os.Environ(), "BAGSEARCH_TEST_ARGS="+c.args, "BAGSEARCH_CACHE="+cache)
		var errs strings.Builder
		cmd.Stderr = &errs
		out, err := cmd.Output()
		got := map[string]bool{}
		for line := range strings.Lines(string(out)) {
			path := strings.Fields(line)[1]
			if strings.Count(c.args, "-root") > 1 && !filepath.IsAbs(path) {
				t.Errorf("%s: %s is not a full path", c.args, path)
			}
			path, _, _ = strings.Cut(path, ":")
			got[strings.TrimPrefix(path, dir+"/")] = true
		}
		if err != nil {
			got[err.Error()] = true
		}
		same := len(got) == len(splitWords(c.want))
		for _, w := range splitWords(c.want) {
			same = same && got[w]
		}
		if !same || !strings.Contains(errs.String(), c.warn) {
			t.Errorf("%s: got %v, want %q and the warning %q: %s", c.args, got, c.want, c.warn, errs.String())
		}
	}
}

func splitWords(s string) []string {
	if strings.HasPrefix(s, "exit status") {
		return []string{s}
	}
	return strings.Fields(s)
}
