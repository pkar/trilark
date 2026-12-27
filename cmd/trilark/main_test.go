package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pkar/trilark"
)

func TestVersion(t *testing.T) {
	var out, diag bytes.Buffer
	if code := run(t.Context(), []string{"--version"}, &out, &diag); code != 0 || out.String() != "trilark "+version+"\n" || diag.Len() != 0 {
		t.Fatal(code, out.String(), diag.String())
	}
}

func TestCLI(t *testing.T) {
	root, cache := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "example.go"), []byte("func One\nfunc Two\n"), 0600); err != nil {
		t.Fatal(err)
	}
	call := func(code int, cmd string, args ...string) string {
		t.Helper()
		var out, diag bytes.Buffer
		argv := append([]string{cmd, "-cache", cache, "-root", root}, args...)
		if got := run(t.Context(), argv, &out, &diag); got != code {
			t.Fatalf("%s: code %d, %s", cmd, got, diag.String())
		}
		return out.String()
	}
	call(0, "index", root)
	var s trilark.Status
	if err := json.Unmarshal([]byte(call(0, "status", "-json")), &s); err != nil || s.Indexed != 1 {
		t.Fatal(err, s)
	}
	if got := call(0, "search", "-i", "one"); got != "example.go:1:func One\n" {
		t.Fatal(got)
	}
	call(1, "search", "absent")
	call(2, "search", "-re", "[")
	var r trilark.Result
	if err := json.Unmarshal([]byte(call(2, "search", "-json", "-limit", "1", "func")), &r); err != nil || !r.Truncated || r.Generation != s.Generation {
		t.Fatal(err, r)
	}
	call(0, "rebuild")
	call(0, "purge")
	if !strings.Contains(call(0, "status"), "generation=0 ") {
		t.Fatal("purge")
	}
}
