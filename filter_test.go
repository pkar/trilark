package trilark

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func filtered(t testing.TB, x *Index, names []string, qs ...Query) Result {
	t.Helper()
	r, err := x.FilterCandidates(t.Context(), names, qs...)
	if err != nil || !r.Complete || r.Truncated || r.Stats.Read != 0 || r.Stats.Pruned+len(r.Paths) != len(names) {
		t.Fatalf("filter: %+v %v", r, err)
	}
	return r
}

func TestFilterCallerList(t *testing.T) {
	root := t.TempDir()
	opt := Options{CacheDir: t.TempDir(), Exclude: []string{"omitted"}}
	for _, name := range []string{"a", "d/b", "d/edit", "d/gone", "omitted", "ignored"} {
		put(t, root, name, "other")
	}
	put(t, root, ".gitignore", "ignored\n")
	put(t, root, "binary", "other\x00")
	put(t, root, "d/upper", "FIRST")
	put(t, root, "d/second", "Second12")
	put(t, root, "large", strings.Repeat("x", maxFile+1))
	names := []string{"d/second", "d/upper", "a", "d/b", "d/upper", "binary", "d/edit", "d/gone", "omitted", "ignored", "large", "new/added"}
	queries := []Query{{Pattern: `Second\d+`, Regexp: true}, {Pattern: "first", IgnoreCase: true}}
	x := open(t, root, opt)
	if r := filtered(t, x, names, queries...); !slices.Equal(r.Paths, names) || r.Stats.UsedPostings {
		t.Fatal(r)
	}
	gen := build(t, x).Generation
	must(t, x.Close())
	x = open(t, root, opt)
	put(t, root, "d/edit", "FIRST")
	put(t, root, "new/added", "FIRST")
	must(t, os.Remove(filepath.Join(root, "d/gone")))
	want := slices.Delete(slices.Clone(names), 2, 4)
	r := filtered(t, x, names, queries...)
	if !slices.Equal(r.Paths, want) || !r.Stats.UsedPostings || r.Generation != gen {
		t.Fatal(r)
	}
	must(t, x.Invalidate("d/b"))
	r = filtered(t, x, names, queries...)
	if !slices.Equal(r.Paths, slices.Delete(slices.Clone(names), 2, 3)) {
		t.Fatal(r)
	}
	for _, broad := range []Query{{Pattern: "x"}, {Pattern: "x|abc", Regexp: true}, {Pattern: "needle", Scan: true}} {
		r = filtered(t, x, names, queries[0], broad)
		if !slices.Equal(r.Paths, names) || r.Stats.UsedPostings {
			t.Fatal(r)
		}
	}
	must(t, x.Invalidate("."))
	if r = filtered(t, x, names, queries...); !slices.Equal(r.Paths, names) {
		t.Fatal(r)
	}
}

func TestFilterBoundaries(t *testing.T) {
	x := open(t, t.TempDir(), Options{CacheDir: t.TempDir()})
	build(t, x)
	q := Query{Pattern: "abc"}
	names := make([]string, 125)
	for i := range names {
		names[i] = fmt.Sprint(i)
	}
	if r := filtered(t, x, names, q); !slices.Equal(r.Paths, names) {
		t.Fatal("unexpected default limit")
	}
	for _, bad := range []string{"../b", "/a", ".", "a/../b", "a\x00b"} {
		if r, e := x.FilterCandidates(t.Context(), []string{bad}, q); !errors.Is(e, fs.ErrInvalid) || r.Complete {
			t.Fatal(bad, r, e)
		}
	}
	for _, qs := range [][]Query{nil, make([]Query, 65), {{Pattern: "abc", Limit: 1}}, {{Pattern: "abc", Scope: "d"}}, {{Pattern: "x"}, {Pattern: "[", Regexp: true}}} {
		if r, e := x.FilterCandidates(t.Context(), names, qs...); e == nil || r.Complete {
			t.Fatal(r, e)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e := x.FilterCandidates(ctx, names, q); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	must(t, x.Close())
	if _, e := x.FilterCandidates(t.Context(), names, q); !errors.Is(e, fs.ErrClosed) {
		t.Fatal(e)
	}
}

func TestAllow(t *testing.T) {
	root := t.TempDir()
	put(t, root, "closed/unreadable", "needle")
	put(t, root, "file", "needle")
	put(t, root, "allowed", "needle")
	opt := Options{CacheDir: t.TempDir(), Allow: func(name string, dir bool) bool {
		if strings.HasPrefix(name, "closed/") {
			t.Fatal("entered denied directory")
		}
		return !(dir && name == "closed" || !dir && name == "file" || name == ".gitignore")
	}}
	if _, e := Open(root, opt); e == nil {
		t.Fatal("no policy key")
	}
	opt.PolicyKey = "policy-v1"
	x := open(t, root, opt)
	g := build(t, x).Generation
	if x.Status().Files != 1 {
		t.Fatal(x.Status())
	}
	r := search(t, x, Query{Pattern: "needle"})
	if len(r.Matches) != 1 || r.Matches[0].Path != "allowed" || r.Protected != 2 {
		t.Fatal(r)
	}
	if open(t, root, opt).Status().Generation != g {
		t.Fatal("not persisted")
	}
	opt.PolicyKey = "policy-v2"
	if open(t, root, opt).Status().Generation != 0 || open(t, root, Options{CacheDir: opt.CacheDir}).Status().Generation != 0 {
		t.Fatal("shared cache")
	}
	put(t, root, ".gitignore", "allowed\n")
	c, err := x.Refresh(t.Context())
	if err == nil || c.Complete || c.ErrorCount != 1 || x.Status().Generation != g {
		t.Fatal(c, err)
	}
}

func TestReplacedRoot(t *testing.T) {
	dir := t.TempDir()
	root := filepath.Join(dir, "tree")
	put(t, root, "file", "other")
	x := open(t, root, Options{CacheDir: t.TempDir()})
	build(t, x)
	must(t, os.Rename(root, filepath.Join(dir, "old")))
	put(t, root, "file", "needle")
	q := Query{Pattern: "needle"}
	r, e := x.FilterCandidates(t.Context(), []string{"file"}, q)
	if r.Complete || !errors.Is(e, ErrRootChanged) {
		t.Fatal(r, e)
	}
	if r, e = x.Candidates(t.Context(), q); r.Complete || !errors.Is(e, ErrRootChanged) {
		t.Fatal(r, e)
	}
	if err := x.Watch(t.Context(), time.Hour, func(Coverage, error) { t.Fatal("watch retried replaced root") }); !errors.Is(err, ErrRootChanged) {
		t.Fatal(err)
	}
	if c, e := x.Refresh(t.Context()); c.Complete || !errors.Is(e, ErrRootChanged) {
		t.Fatal(c, e)
	}
}

func TestWatchShutdownAndConcurrentInvalidation(t *testing.T) {
	root := t.TempDir()
	put(t, root, "file", "other")
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	x := open(t, root, Options{CacheDir: t.TempDir(), PolicyKey: "test", Allow: func(string, bool) bool { once.Do(func() { close(started); <-release }); return true }})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	published := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		done <- x.Watch(ctx, time.Hour, func(c Coverage, e error) {
			if e != nil || !c.Complete {
				t.Errorf("watch: %+v %v", c, e)
			}
			published <- struct{}{}
		})
	}()
	select {
	case <-started:
	case <-ctx.Done():
		close(release)
		t.Fatal(ctx.Err())
	}
	blocked, stop := context.WithCancel(ctx)
	stop()
	_, e := x.Rebuild(blocked)
	if !errors.Is(e, context.Canceled) {
		t.Error(e)
	}
	e = x.Invalidate("file")
	close(release)
	must(t, e)
	select {
	case <-published:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	q := Query{Pattern: "needle"}
	names := []string{"file"}
	if len(filtered(t, x, names, q).Paths) != 1 {
		t.Fatal("lost invalidation during build")
	}
	build(t, x)
	if len(filtered(t, x, names, q).Paths) != 0 {
		t.Fatal("not reconciled")
	}
	must(t, x.Close())
	select {
	case e := <-done:
		if !errors.Is(e, fs.ErrClosed) {
			t.Fatal(e)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}
