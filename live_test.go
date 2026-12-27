package trilark

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func must(t testing.TB, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}

func TestReconcile(t *testing.T) {
	root := t.TempDir()
	opt := Options{CacheDir: t.TempDir()}
	put(t, root, "gone", "needle")
	put(t, root, "old", "needle")
	put(t, root, "edit", "xxxxxx")
	put(t, root, "atomic", "xxxxxx")
	put(t, root, "bin", "\x00xxxxx")
	x := open(t, root, opt)
	first := build(t, x)
	if build(t, x).Generation != first.Generation {
		t.Fatal("unchanged generation")
	}
	file := func(n string) string { return filepath.Join(root, n) }
	st, e := os.Stat(file("edit"))
	must(t, e)
	must(t, os.Remove(file("gone")))
	must(t, os.Rename(file("old"), file("renamed")))
	put(t, root, "edit", "needle")
	must(t, os.Chtimes(file("edit"), st.ModTime(), st.ModTime()))
	put(t, root, "tmp", "needle")
	must(t, os.Rename(file("tmp"), file("atomic")))
	put(t, root, "new", "needle")
	put(t, root, "bin", "needle")
	q := Query{Pattern: "needle"}
	for _, handle := range []*Index{x, open(t, root, opt)} {
		r := search(t, handle, q)
		if r.Stats.Dirty != 5 || len(r.Matches) != 5 || r.Matches[4].Path != "renamed" {
			t.Fatalf("%+v", r)
		}
	}
	c := build(t, x)
	if c.Generation <= first.Generation {
		t.Fatal(c)
	}
	must(t, x.Invalidate("edit"))
	if r := search(t, x, Query{Pattern: "absent"}); r.Stats.Read != 1 || r.Stats.Dirty != 1 {
		t.Fatal(r)
	}
	build(t, x)
	if search(t, x, q).Stats.Dirty != 0 {
		t.Fatal("not reconciled")
	}
}

func TestRecovery(t *testing.T) {
	root := t.TempDir()
	opt := Options{CacheDir: t.TempDir()}
	put(t, root, "f", "needle")
	x := open(t, root, opt)
	g := build(t, x).Generation
	disk := filepath.Join(x.dir, "tree.idx")
	for _, p := range []string{x.dir, disk} {
		i, e := os.Stat(p)
		must(t, e)
		if !private(i) {
			t.Fatal(i.Mode())
		}
	}
	put(t, x.dir, "pending", "partial")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, e := x.Rebuild(ctx)
	if !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	if open(t, root, opt).Status().Generation != g {
		t.Fatal("lost snapshot")
	}
	put(t, root, ".gitignore", "[")
	if c, e := x.Refresh(t.Context()); e == nil || c.Complete || len(c.Errors) == 0 || x.Status().Generation != g {
		t.Fatal(c, e)
	}
	must(t, os.Remove(filepath.Join(root, ".gitignore")))
	b, e := os.ReadFile(disk)
	must(t, e)
	b[len(b)-1] ^= 1
	must(t, os.WriteFile(disk, b, 0600))
	y := open(t, root, opt)
	if y.Status().Warning == "" || len(search(t, y, Query{Pattern: "needle"}).Matches) != 1 {
		t.Fatal("corrupt index not bypassed")
	}
	build(t, y)
	if _, e = os.Stat(filepath.Join(y.dir, "pending")); !errors.Is(e, fs.ErrNotExist) {
		t.Fatal(e)
	}
	must(t, y.Purge())
	if open(t, root, opt).Status().Generation != 0 {
		t.Fatal("purge")
	}
	must(t, y.Close())
	if _, e = y.Search(t.Context(), Query{Pattern: "x"}); !errors.Is(e, fs.ErrClosed) {
		t.Fatal(e)
	}
}

func TestUnreadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("privileged reader")
	}
	root := t.TempDir()
	put(t, root, "no", "needle")
	x := open(t, root, Options{CacheDir: t.TempDir()})
	g := build(t, x).Generation
	must(t, os.Chmod(filepath.Join(root, "no"), 0))
	r, e := x.Search(t.Context(), Query{Pattern: "needle"})
	if e != nil || r.Complete || len(r.Errors) != 1 {
		t.Fatal(r, e)
	}
	if _, e = x.Refresh(t.Context()); e == nil || x.Status().Generation != g {
		t.Fatal(e)
	}
}

func TestWatch(t *testing.T) {
	root := t.TempDir()
	opt := Options{CacheDir: t.TempDir()}
	x := open(t, root, opt)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var first int64
	err := x.Watch(ctx, 100*time.Millisecond, func(c Coverage, err error) {
		must(t, err)
		if first == 0 {
			first = c.Generation
			put(t, root, "live", "needle")
		} else if c.Generation != first {
			y := open(t, root, opt)
			if y.Status().Generation != c.Generation || search(t, y, Query{Pattern: "needle"}).Stats.Dirty != 0 {
				t.Fatal(y.Status())
			}
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestConcurrent(t *testing.T) {
	root := t.TempDir()
	put(t, root, "stable", "needle")
	x := open(t, root, Options{CacheDir: t.TempDir()})
	build(t, x)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 40 {
				r, e := x.Search(t.Context(), Query{Pattern: "needle"})
				if e != nil || len(r.Matches) == 0 || r.Matches[0].Path != "stable" {
					t.Errorf("%+v %v", r, e)
					return
				}
			}
		})
	}
	for i := range 20 {
		put(t, root, "tmp", fmt.Sprintf("needle%d", i))
		must(t, os.Rename(filepath.Join(root, "tmp"), filepath.Join(root, "volatile")))
		must(t, x.Invalidate("volatile"))
		build(t, x)
	}
	wg.Wait()
}

func TestOverflowAndScan(t *testing.T) {
	root := t.TempDir()
	put(t, root, "file", "nothing")
	x := open(t, root, Options{CacheDir: t.TempDir()})
	build(t, x)
	q := Query{Pattern: "absent"}
	for i := 0; i <= maxDirty; i++ {
		must(t, x.Invalidate(fmt.Sprint(i)))
	}
	if r := search(t, x, q); r.Stats.Read != 1 {
		t.Fatal(r)
	}
	build(t, x)
	if r := search(t, x, q); r.Stats.Read != 0 {
		t.Fatal(r)
	}
	q.Scan = true
	if r := search(t, x, q); r.Stats.Read != 1 || r.Stats.UsedPostings {
		t.Fatal(r)
	}
}

func TestLinks(t *testing.T) {
	root := t.TempDir()
	put(t, root, ".env", "needle")
	must(t, os.Link(filepath.Join(root, ".env"), filepath.Join(root, "alias")))
	x := open(t, root, Options{CacheDir: t.TempDir()})
	if c := build(t, x); c.Eligible != 0 || c.Protected != 2 {
		t.Fatal(c)
	}
	must(t, os.Symlink(".env", filepath.Join(root, ".gitignore")))
	r, e := x.Search(t.Context(), Query{Pattern: "needle"})
	if e != nil || r.Complete || r.ErrorCount != 1 {
		t.Fatal(r, e)
	}
}

func TestDirectoryChangedDuringWalk(t *testing.T) {
	root := t.TempDir()
	put(t, root, "first", "one")
	x := open(t, root, Options{CacheDir: t.TempDir()})
	c := Coverage{Complete: true}
	must(t, x.walk(t.Context(), &c, nil, func(_ *os.Root, _ string, _ stamp) bool { put(t, root, "second", "two"); return true }))
	if c.Complete || c.ErrorCount != 1 {
		t.Fatal(c)
	}
}
