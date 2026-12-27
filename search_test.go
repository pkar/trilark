package trilark

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func build(t testing.TB, x *Index) Coverage {
	t.Helper()
	c, e := x.Refresh(t.Context())
	if e != nil || !c.Complete {
		t.Fatalf("refresh: %+v %v", c, e)
	}
	return c
}

func search(t testing.TB, x *Index, q Query) Result {
	t.Helper()
	r, e := x.Search(t.Context(), q)
	if e != nil || !r.Complete {
		t.Fatalf("search: %+v %v", r.Coverage, e)
	}
	return r
}

// Reference deliberately doesn't use the walk, planner or line splitter.
func reference(t *testing.T, root string, q Query) []Match {
	t.Helper()
	expr := q.Pattern
	if !q.Regexp {
		expr = regexp.QuoteMeta(expr)
	}
	if q.IgnoreCase {
		expr = "(?i)" + expr
	}
	re := regexp.MustCompile(expr)
	entries, e := os.ReadDir(root)
	if e != nil {
		t.Fatal(e)
	}
	var want []Match
	for _, ent := range entries {
		data, e := os.ReadFile(filepath.Join(root, ent.Name()))
		if e != nil {
			t.Fatal(e)
		}
		if bytes.IndexByte(data, 0) >= 0 || len(data) == 0 {
			continue
		}
		for i, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
			if re.MatchString(line) {
				want = append(want, Match{Path: ent.Name(), Line: i + 1, Text: line})
			}
		}
	}
	return want
}

func TestAgainstScan(t *testing.T) {
	root := t.TempDir()
	for i, s := range []string{"First\nfunc HandleRequest\nend", " func Serve\nHandle\n", "Key\nſource\nΣίσυφος\n", "SOURCE\nKEY", "Café\n漢字", "abc\xffdef\n", "foo\nbaz\nquux", "func\x00bad", "", "\n\nx", "aaa\r\n", "KKK\nſſſ\n"} {
		put(t, root, fmt.Sprint(i), s)
	}
	for i := range 40 {
		put(t, root, fmt.Sprintf("f%02d", i), "func common\n")
	}
	x := open(t, root, Options{CacheDir: t.TempDir()})
	build(t, x)
	entries, err := os.ReadDir(root)
	must(t, err)
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	var qs []Query
	for _, p := range []string{"a", "ab", "func ", "common", "漢字", "HandleRequest", "NOTFOUND", "café", "key", "kkk", "sss", "source", "ΣΊΣΥΦΟΣ"} {
		for _, fold := range []bool{false, true} {
			qs = append(qs, Query{Pattern: p, IgnoreCase: fold})
		}
	}
	for _, p := range []string{`(Handle)?Request`, `Handle(Request)?`, `Handle|quux`, `Handle|x`, `(?:foo|baz|abc)+`, `(?:foo)?`, `^$`, `a{0,3}`, `abc\x{FFFD}def`, `(?i:source|key)`, `(?i)KKK|SSS`, `^func\s+\w+`, `(?i)café`, `\p{Greek}+`, `(?:common){0,1}x`, `foo.*|.*baz`, `(?:Serve){1,2}`, `\b`} {
		qs = append(qs, Query{Pattern: p, Regexp: true})
	}
	for _, q := range qs {
		batch := filtered(t, x, names, q)
		q.Limit = 10000
		want := reference(t, root, q)
		r := search(t, x, q)
		if !reflect.DeepEqual(want, r.Matches) {
			t.Fatalf("%+v: got %+v want %+v", q, r.Matches, want)
		}
		paths, e := x.Candidates(t.Context(), q)
		if e != nil || !paths.Complete {
			t.Fatal(paths, e)
		}
		for _, m := range want {
			if !slices.Contains(batch.Paths, m.Path) {
				t.Fatal(q, m.Path, batch)
			}
			if !slices.Contains(paths.Paths, m.Path) {
				t.Fatal(q, m.Path, paths)
			}
		}
	}
}

func TestFallbackAndLimits(t *testing.T) {
	root := t.TempDir()
	rng := rand.New(rand.NewPCG(1, 2))
	data := make([]byte, 100000)
	for i := range data {
		data[i] = byte(32 + rng.IntN(94))
	}
	put(t, root, "large", string(data)+"\nneedle")
	put(t, root, "small", "a\nneedle\nb\nneedle\nc\n")
	x := open(t, root, Options{CacheDir: t.TempDir()})
	build(t, x)
	if x.Status().Unindexed != 1 {
		t.Fatal(x.Status())
	}
	q := Query{Pattern: "needle", Limit: 3, Context: 1}
	r := search(t, x, q)
	if len(r.Matches) != 3 || r.Matches[1].Before[0] != "a" || r.Matches[1].After[0] != "b" {
		t.Fatal("context or fallback")
	}
	q.Limit = 2
	r, e := x.Search(t.Context(), q)
	if e != nil || r.Complete || !r.Truncated || len(r.Matches) != 2 {
		t.Fatal(r.Coverage, e)
	}
	q.Limit = 1
	r, e = x.Candidates(t.Context(), q)
	if e != nil || r.Complete || !r.Truncated || len(r.Paths) != 1 {
		t.Fatal(r, e)
	}
	put(t, root, "huge", strings.Repeat("x", maxFile+1))
	r, e = x.Search(t.Context(), Query{Pattern: "absent"})
	if e != nil || r.Complete || r.Oversized != 1 {
		t.Fatal(r, e)
	}
	for _, bad := range []Query{{}, {Pattern: "[", Regexp: true}, {Pattern: "a", Scope: "../b"}, {Pattern: "a", Context: 11}, {Pattern: "a", Include: []string{"["}}, {Pattern: "a", Limit: -1}} {
		if _, e = x.Search(t.Context(), bad); e == nil {
			t.Fatal(bad)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, e = x.Search(ctx, q); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}

func TestPolicy(t *testing.T) {
	root := t.TempDir()
	cache := t.TempDir()
	opt := Options{CacheDir: cache, Exclude: []string{"private/"}}
	put(t, root, ".gitignore", "# comment\n/root.go\n*.log\n**/tmp/\n!keep.log\n\\#file\nfoo/**/bar\n")
	put(t, root, "src/.gitignore", "!ok.log\n/skip.go\n*.txt\n!yes.txt\n")
	for _, p := range []string{".git/config", ".env.local", ".aws/config", "id_rsa", "certificate.key", ".schain", "credentials.json", ".trilark/tree.idx", "private/hidden.go", "root.go", "x.log", "src/skip.go", "src/not.txt", "src/tmp/foo.go", "foo/bar", "foo/a/bar", "#file", "keep.log", "src/yes.txt", "src/root.go", "src/ok.log", "src/sub/skip.go"} {
		put(t, root, p, "needle")
	}
	outside := t.TempDir()
	put(t, outside, "needle", "needle")
	for _, p := range []string{outside, filepath.Join(outside, "needle")} {
		if e := os.Symlink(p, filepath.Join(root, "link-"+filepath.Base(p))); e != nil {
			t.Fatal(e)
		}
	}
	x := open(t, root, opt)
	c := build(t, x)
	if c.Symlinks != 2 || c.Protected != 8 || c.Ignored != 9 {
		t.Fatalf("%+v", c)
	}
	q := Query{Pattern: "needle"}
	r := search(t, x, q)
	var got []string
	for _, m := range r.Matches {
		got = append(got, m.Path)
	}
	if !slices.Equal(got, []string{"keep.log", "src/ok.log", "src/root.go", "src/sub/skip.go", "src/yes.txt"}) {
		t.Fatal(got)
	}
	q.Scope = "src"
	q.Include = []string{"**/*.go"}
	q.Exclude = []string{"src/sub/"}
	r = search(t, x, q)
	if len(r.Matches) != 1 || r.Matches[0].Path != "src/root.go" {
		t.Fatal(r)
	}
	put(t, root, "src/.gitignore", "root.go\n")
	r = search(t, x, q)
	if len(r.Matches) != 1 || r.Matches[0].Path != "src/skip.go" {
		t.Fatal(r)
	}
	if _, e := Open(root, Options{CacheDir: filepath.Join(root, "cache")}); e == nil {
		t.Fatal("in-tree cache")
	}
	if _, e := Open(filepath.Join(root, ".git"), opt); e == nil {
		t.Fatal("git root")
	}
	if open(t, root, Options{CacheDir: cache}).Status().Generation != 0 || open(t, outside, opt).Status().Generation != 0 {
		t.Fatal("shared policy or root")
	}
}

func TestGlobClasses(t *testing.T) {
	for _, tc := range []struct {
		glob, name string
		want       bool
	}{
		{"a[!b].go", "ab.go", false}, {"a[!b].go", "ac.go", true}, {"a/**/b/**/c", "a/b/c", true}, {"a/**/b/**/c", "a/sub/b/c", true}, {"/test", "nested/test", false}, {"a/**", "a", false}, {"*.go", "a/b.go", true},
	} {
		r, e := filterRule(tc.glob)
		must(t, e)
		if r.matches(tc.name, false) != tc.want {
			t.Error(tc)
		}
	}
}
