package trilark

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRootIdentity(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "tree")
	put(t, root, "entry", "old")
	info, err := os.Stat(root)
	must(t, err)
	opt := Options{CacheDir: t.TempDir(), ExpectedRoot: info}
	original := open(t, root, opt)
	gen := build(t, original).Generation
	// Adding a directory entry must not change the cache identity.
	put(t, root, "added", "new")
	alias := filepath.Join(dir, "alias")
	must(t, os.Symlink(root, alias))
	reused := open(t, alias, opt)
	if reused.Status().Generation != gen {
		t.Fatal("missed compatible cache", reused.Status())
	}
	if r := filtered(t, reused, []string{"entry", "added"}, Query{Pattern: "new"}); !slices.Equal(r.Paths, []string{"added"}) {
		t.Fatal(r)
	}
	must(t, reused.Close())
	must(t, os.Rename(root, filepath.Join(dir, "moved")))
	put(t, root, "entry", "new")
	if x, err := Open(root, opt); !errors.Is(err, ErrRootChanged) {
		if x != nil {
			x.Close()
		}
		t.Fatal("opened replacement with original authorization", err)
	}
	opt.ExpectedRoot = nil
	replacement := open(t, root, opt)
	if replacement.Status().Generation != 0 {
		t.Fatal("replacement inherited old snapshot")
	}
	newGen := build(t, replacement).Generation
	must(t, original.Purge())
	if open(t, root, opt).Status().Generation != newGen {
		t.Fatal("purging old root removed replacement snapshot")
	}
}

func TestIndependentNestedRoots(t *testing.T) {
	root, cache := t.TempDir(), t.TempDir()
	const left = "one/component"
	const right = "two[1]/component"
	put(t, root, "loose", "shared")
	put(t, root, left+"/.git/HEAD", "shared")
	put(t, root, right+"/.git", "gitdir: ../../one/component/.git\n")
	put(t, root, left+"/.gitignore", "ignored\n")
	put(t, root, left+"/ignored", "shared")
	put(t, root, left+"/entry", "shared alpha")
	put(t, root, right+"/entry", "shared beta")
	put(t, root, right+"/ignored", "shared")
	must(t, os.Symlink(filepath.Join(root, left), filepath.Join(root, "alias")))
	// The caller knows the boundaries. Neither Git metadata nor a child
	// .gitignore should be opened by the enclosing walk.
	outer := open(t, root, Options{CacheDir: cache, PolicyKey: "boundaries-v1", Allow: func(name string, dir bool) bool {
		if strings.HasPrefix(name, left+"/") || strings.HasPrefix(name, right+"/") {
			t.Fatalf("entered child: %s", name)
		}
		return !dir || name != left && name != right
	}})
	opt := Options{CacheDir: cache}
	a := open(t, filepath.Join(root, left), opt)
	b := open(t, filepath.Join(root, right), opt)
	for _, tc := range []struct {
		x    *Index
		want []string
	}{
		{outer, []string{"loose"}},
		{a, []string{"entry"}},
		{b, []string{"entry", "ignored"}},
	} {
		build(t, tc.x)
		q := Query{Pattern: "shared"}
		indexed := search(t, tc.x, q)
		q.Scan = true
		direct := search(t, tc.x, q)
		if !reflect.DeepEqual(indexed.Matches, direct.Matches) {
			t.Fatal(indexed, direct)
		}
		var got []string
		for _, m := range indexed.Matches {
			got = append(got, m.Path)
		}
		if !slices.Equal(got, tc.want) {
			t.Fatal(got, tc.want)
		}
	}
	q := Query{Pattern: "alpha"}
	names := []string{"entry"}
	if len(filtered(t, a, names, q).Paths) != 1 || len(filtered(t, b, names, q).Paths) != 0 {
		t.Fatal("mixed roots")
	}
	must(t, b.Invalidate("entry"))
	if len(filtered(t, b, names, q).Paths) != 1 || len(filtered(t, a, names, Query{Pattern: "beta"}).Paths) != 0 {
		t.Fatal("invalidation crossed roots")
	}
	// A different policy over the same directory must not share the snapshot.
	opt.PolicyKey = "boundaries-v1"
	if open(t, root, opt).Status().Generation != 0 {
		t.Fatal("shared with missing callback")
	}
	opt.Exclude = []string{"/one/component/"}
	if r := search(t, open(t, root, opt), Query{Pattern: "alpha"}); len(r.Matches) != 0 {
		t.Fatal(r)
	}
}

func TestSharedRootReaders(t *testing.T) {
	root := t.TempDir()
	put(t, root, "x/file", "needle")
	put(t, root, "y/file", "other")
	x := open(t, root, Options{CacheDir: t.TempDir()})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ready := make(chan Coverage, 1)
	done := make(chan error, 1)
	go func() {
		done <- x.Watch(ctx, time.Hour, func(c Coverage, err error) {
			if err != nil {
				t.Error(err)
			}
			ready <- c
		})
	}()
	var c Coverage
	select {
	case c = <-ready:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if !c.Complete || c.Generation == 0 {
		t.Fatal(c)
	}
	var readers sync.WaitGroup
	for _, tc := range []struct{ names, want []string }{
		{[]string{"x/file"}, []string{"x/file"}},
		{[]string{"y/file"}, nil},
		{[]string{"y/file", "x/file"}, []string{"x/file"}},
	} {
		readers.Go(func() {
			for range 20 {
				r, err := x.FilterCandidates(ctx, tc.names, Query{Pattern: "needle"})
				if err != nil || !r.Complete || r.Generation != c.Generation || !slices.Equal(r.Paths, tc.want) {
					t.Errorf("%v: %+v %v", tc.names, r, err)
					return
				}
			}
		})
	}
	readers.Wait()
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
