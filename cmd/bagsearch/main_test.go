package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestAnUnsyncedFolderSaysSo(t *testing.T) {
	if os.Getenv("BAGSEARCH_TEST_MAIN") != "" {
		os.Args = []string{"bagsearch", "-model", "none", "search", "deploy"}
		main()
		return
	}
	c := exec.Command(os.Args[0], "-test.run", "^TestAnUnsyncedFolderSaysSo$")
	c.Dir, c.Env = t.TempDir(), append(os.Environ(), "BAGSEARCH_TEST_MAIN=1", "BAGSEARCH_CACHE="+t.TempDir())
	if out, err := c.CombinedOutput(); err != nil || !strings.Contains(string(out), "nothing is indexed for "+c.Dir) {
		t.Errorf("a search before a sync: %v, %q", err, out)
	}
}

func TestSearchSyncsFirstOnlyWithTheFlag(t *testing.T) {
	if a := os.Getenv("BAGSEARCH_TEST_ARGS"); a != "" {
		os.Args = strings.Fields("bagsearch -model none -db ../index " + a)
		main()
		os.Exit(0) // or the test binary prints PASS on stdout
	}
	t.Chdir(t.TempDir())
	for _, s := range []struct{ note, args, want string }{
		{"a.md", "-sync search deploy", "exit status 0 +line"},
		{"b.md", "search deploy", "exit status 0 +line"},
		{"b.md", "-sync list", "exit status 2"},
		{"b.md", "-sync search deploy", "exit status 0 +line +line"},
		{"b.md", "-root gone -sync search deploy", "exit status 1"},
	} {
		os.WriteFile(s.note, []byte("# Deploy"), 0o644) // a failure shows as a missing hit
		c := exec.Command(os.Args[0], "-test.run", "^"+t.Name()+"$")
		c.Env = append(os.Environ(), "BAGSEARCH_TEST_ARGS="+s.args)
		out, _ := c.Output() // the exit code is in got; a sync message on stdout is one line too many
		if got := c.ProcessState.String() + strings.Repeat(" +line", strings.Count(string(out), "\n")); got != s.want {
			t.Errorf("%s: got %s, want %s: %s", s.args, got, s.want, out)
		}
	}
}
