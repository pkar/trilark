package trilark

import (
	"fmt"
	"path/filepath"
	"testing"
)

// Use the same synthetic corpus for each benchmark. No repository source or
// index is needed. Each file has common boilerplate and one generated name.
func fixture(b *testing.B) (*Index, string) {
	b.Helper()
	root := b.TempDir()
	for i := range 1500 {
		name := fmt.Sprintf("pkg%02d/file%04d.go", i%30, i)
		src := fmt.Sprintf("package example\n\nfunc Handle%04d() string { return %q }\n", i, name)
		if i == 750 {
			src += "func VeryUniqueHandler() {}\n"
		}
		put(b, root, name, src)
	}
	return open(b, root, Options{CacheDir: b.TempDir()}), root
}

func BenchmarkBuild(b *testing.B) {
	x, _ := fixture(b)
	b.ReportAllocs()
	for b.Loop() {
		if _, e := x.Rebuild(b.Context()); e != nil {
			b.Fatal(e)
		}
	}
	b.ReportMetric(float64(x.Status().DiskBytes), "disk-B")
}

func BenchmarkSearch(b *testing.B) {
	x, _ := fixture(b)
	build(b, x)
	for _, tc := range []struct {
		name string
		q    Query
	}{
		{"selective", Query{Pattern: "VeryUniqueHandler"}},
		{"broad", Query{Pattern: "func "}},
		{"broad_scan", Query{Pattern: "func ", Scan: true}},
		{"miss", Query{Pattern: "NotInTheseFiles"}},
		{"regexp", Query{Pattern: `VeryUnique\w+\(`, Regexp: true}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			var r Result
			tc.q.Limit = 5000
			for b.Loop() {
				r = search(b, x, tc.q)
			}
			b.ReportMetric(float64(r.Stats.Candidates), "candidates/op")
			b.ReportMetric(float64(r.Stats.Bytes), "read-B/op")
		})
	}
}

func BenchmarkRefresh(b *testing.B) {
	x, root := fixture(b)
	build(b, x)
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		b.StopTimer()
		put(b, root, "pkg00/file0000.go", fmt.Sprintf("func Changed%d(){}", i))
		b.StartTimer()
		build(b, x)
	}
}

// The idle cost is a single no-change pass, excluding the watcher's delay.
func BenchmarkIdleRefresh(b *testing.B) {
	x, _ := fixture(b)
	g := build(b, x).Generation
	b.ReportAllocs()
	for b.Loop() {
		if build(b, x).Generation != g {
			b.Fatal("unchanged tree republished")
		}
	}
}

func BenchmarkFilterCandidates(b *testing.B) {
	x, root := fixture(b)
	gen := build(b, x).Generation
	var names []string
	for _, r := range x.snap.files {
		names = append(names, r.Name)
	}
	// Compare a shared handle with loading the same warm snapshot per request.
	b.Run("reopen_selective", func(b *testing.B) {
		opt := Options{CacheDir: filepath.Dir(x.dir), ExpectedRoot: x.rootInfo}
		b.ReportAllocs()
		for b.Loop() {
			y, err := Open(root, opt)
			must(b, err)
			r := filtered(b, y, names, Query{Pattern: "VeryUniqueHandler"})
			must(b, y.Close())
			if r.Generation != gen || len(r.Paths) != 1 {
				b.Fatal("did not reuse snapshot")
			}
		}
	})
	for _, tc := range []struct {
		name string
		qs   []Query
	}{
		{"selective", []Query{{Pattern: "VeryUniqueHandler"}}},
		{"batch", []Query{{Pattern: "VeryUniqueHandler"}, {Pattern: "MissingDefinition"}, {Pattern: `Handle012\d`, Regexp: true}}},
		{"broad", []Query{{Pattern: "func "}}},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			var r Result
			for b.Loop() {
				r = filtered(b, x, names, tc.qs...)
			}
			b.ReportMetric(float64(r.Stats.Candidates), "candidates/op")
		})
	}
}
