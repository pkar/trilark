package trilark

import (
	"os"
	"path/filepath"
	"testing"
)

func put(t testing.TB, root, name, text string) {
	t.Helper()
	p := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

func open(t testing.TB, root string, opt Options) *Index {
	t.Helper()
	x, e := Open(root, opt)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { x.Close() })
	return x
}

func TestLiteral(t *testing.T) {
	root := t.TempDir()
	opt := Options{CacheDir: t.TempDir()}
	put(t, root, "a", "one\nHandleRequest\n")
	put(t, root, "b", "other")
	x := open(t, root, opt)
	c, e := x.Refresh(t.Context())
	if e != nil {
		t.Fatal(e)
	}
	x.Close()
	y := open(t, root, opt)
	r, e := y.Search(t.Context(), Query{Pattern: "HandleRequest"})
	if e != nil || !r.Complete || len(r.Matches) != 1 || r.Matches[0].Line != 2 || r.Stats.Read != 1 || r.Generation != c.Generation {
		t.Fatalf("%+v %v", r, e)
	}
}
