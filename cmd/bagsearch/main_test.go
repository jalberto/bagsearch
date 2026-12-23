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
