// Package trilark indexes working trees and verifies matches on current file bytes.
package trilark

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	maxFile    = 2 << 20
	maxEntries = 100000
	maxDirty   = 4096
	maxGrams   = 4 << 20
	maxPerFile = 16384
	maxBytes   = 512 << 20
)

// Options defines the build and search policy. CacheDir must be trusted and
// outside the tree. Exclude uses root-relative ignore patterns (no negation).
type Options struct {
	CacheDir string
	Exclude  []string
	// Allow may further restrict traversal and content reads, including policy
	// files. It receives a slash-separated relative path and whether it is a
	// directory. It must be concurrency-safe and must not call back into Index.
	Allow func(name string, dir bool) bool
	// PolicyKey identifies the Allow policy for cache isolation. Required with
	// Allow; change it when permissions or the policy definition change.
	PolicyKey string
	// ExpectedRoot optionally pins Open to an already authorized directory.
	// Pass its os.Stat or File.Stat result. If the opened directory is not
	// the same file, Open returns ErrRootChanged before accessing the cache.
	ExpectedRoot fs.FileInfo
}

// Status describes the last published snapshot, not necessarily the live tree.
// Warning reports a damaged snapshot; queries then scan instead.
type Status struct {
	Generation                        int64
	Files, Indexed, Binary, Unindexed int
	DiskBytes                         int64
	Warning                           string
}

// Coverage describes one traversal. Complete refers to eligible text files only.
type Coverage struct {
	Generation                                                         int64
	Complete, Truncated                                                bool
	Visited, Eligible, Ignored, Protected, Symlinks, Binary, Oversized int
	ErrorCount                                                         int
	Errors                                                             []string
}

func (c *Coverage) problem(name string, err error) {
	c.Complete = false
	c.ErrorCount++
	if len(c.Errors) < 32 {
		c.Errors = append(c.Errors, fmt.Sprintf("%s: %v", name, err))
	}
}

func (c *Coverage) truncate() { c.Complete = false; c.Truncated = true }

type stamp struct {
	Dev, Ino                uint64
	Changed, Modified, Size int64
}

func identity(info fs.FileInfo) stamp {
	s := info.Sys().(*syscall.Stat_t)
	return stamp{uint64(s.Dev), s.Ino, changeTime(s), info.ModTime().UnixNano(), info.Size()}
}

const (
	text byte = iota
	binaryFile
	fallback
)

type record struct {
	Name  string
	Stamp stamp
	Kind  byte
	Grams []uint16
}
type snapshot struct {
	Status
	files []record
	ids   map[string]int
	posts map[uint16][]int
}

func prepare(records []record, generation, size int64) *snapshot {
	s := &snapshot{
		Status: Status{Generation: generation, Files: len(records), DiskBytes: size},
		files:  records,
		ids:    make(map[string]int, len(records)),
		posts:  make(map[uint16][]int),
	}
	for id, r := range records {
		s.ids[r.Name] = id
		switch r.Kind {
		case text:
			s.Indexed++
			for _, g := range r.Grams {
				s.posts[g] = append(s.posts[g], id)
			}
		case binaryFile:
			s.Binary++
		default:
			s.Unindexed++
		}
	}
	return s
}

// Index allows concurrent readers. Builds serialize; readers retain an immutable
// snapshot while a new generation is being built.
type Index struct {
	root     *os.Root
	rootInfo fs.FileInfo
	allow    func(string, bool) bool
	dir      string
	exclude  []rule
	life     sync.RWMutex
	closed   bool
	writer   chan struct{}
	mu       sync.RWMutex
	snap     *snapshot
	dirty    map[string]uint64
	revision uint64
	done     chan struct{}
}

// Open loads a private snapshot or starts in scan mode. It never builds implicitly.
func Open(root string, opt Options) (*Index, error) {
	if (opt.Allow != nil && opt.PolicyKey == "") || strings.ContainsRune(opt.PolicyKey, 0) {
		return nil, errors.New("invalid or missing policy key")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	abs, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, err
	}
	for _, part := range strings.Split(abs, "/") {
		if protected(part) {
			return nil, errors.New("protected root")
		}
	}
	var rules []rule
	for _, p := range opt.Exclude {
		r, err := filterRule(p)
		if err != nil {
			return nil, err
		}
		rules = append(rules, r)
	}
	tree, err := os.OpenRoot(abs)
	if err != nil {
		return nil, err
	}
	rootInfo, err := tree.Stat(".")
	if err != nil {
		tree.Close()
		return nil, err
	}
	if opt.ExpectedRoot != nil && !os.SameFile(rootInfo, opt.ExpectedRoot) {
		tree.Close()
		return nil, ErrRootChanged
	}
	dir, err := cacheDir(abs, rootInfo, opt)
	if err != nil {
		tree.Close()
		return nil, err
	}
	s, err := load(dir)
	if err != nil {
		s = prepare(nil, 0, 0)
		if !errors.Is(err, fs.ErrNotExist) {
			s.Warning = err.Error()
		}
	}
	return &Index{
		root: tree, rootInfo: rootInfo, dir: dir, exclude: rules, snap: s,
		allow: opt.Allow, writer: make(chan struct{}, 1),
		dirty: map[string]uint64{}, done: make(chan struct{}),
	}, nil
}

// ErrRootChanged means the root path no longer names the opened directory.
// Stop using this handle and reauthorize the root before reopening it.
var ErrRootChanged = errors.New("index root changed")

func (x *Index) checkRoot() error {
	info, err := os.Lstat(x.root.Name())
	if err != nil || !os.SameFile(info, x.rootInfo) {
		return ErrRootChanged
	}
	return nil
}

// Status returns the current in-memory snapshot's metadata.
func (x *Index) Status() Status { x.mu.RLock(); defer x.mu.RUnlock(); return x.snap.Status }

// Close stops watchers and waits for active reads and builds.
func (x *Index) Close() error {
	x.life.Lock()
	defer x.life.Unlock()
	if x.closed {
		return nil
	}
	x.closed = true
	close(x.done)
	return x.root.Close()
}

// Invalidate forces a root-relative file to be read again until refreshed.
// Use "." to invalidate the whole tree, for example after an event overflow.
func (x *Index) Invalidate(name string) error {
	if !fs.ValidPath(name) || len(name) > 4096 || strings.ContainsRune(name, 0) {
		return fs.ErrInvalid
	}
	x.life.RLock()
	defer x.life.RUnlock()
	if x.closed {
		return fs.ErrClosed
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	// Keep new names too: a concurrent build might be about to publish them.
	if len(x.dirty) >= maxDirty || name == "." || x.dirty["."] != 0 {
		clear(x.dirty)
		name = "."
	}
	x.revision++
	x.dirty[name] = x.revision
	return nil
}

func (x *Index) view() (*snapshot, map[string]uint64, uint64) {
	x.mu.RLock()
	defer x.mu.RUnlock()
	d := make(map[string]uint64, len(x.dirty))
	for k, v := range x.dirty {
		d[k] = v
	}
	return x.snap, d, x.revision
}

// Refresh reconciles the tree, reusing signatures for unchanged files.
func (x *Index) Refresh(ctx context.Context) (Coverage, error) { return x.refresh(ctx, false) }

// Rebuild discards all cached signatures, including negative binary decisions.
func (x *Index) Rebuild(ctx context.Context) (Coverage, error) { return x.refresh(ctx, true) }

func (x *Index) refresh(ctx context.Context, force bool) (Coverage, error) {
	x.life.RLock()
	defer x.life.RUnlock()
	if x.closed {
		return Coverage{}, fs.ErrClosed
	}
	select {
	case x.writer <- struct{}{}:
		defer func() { <-x.writer }()
	case <-ctx.Done():
		return Coverage{}, ctx.Err()
	}
	old, dirty, rev := x.view()
	c := Coverage{Generation: old.Generation, Complete: true}
	force = force || dirty["."] != 0
	changed := force || old.Generation == 0 || len(dirty) != 0
	files := make([]record, 0, len(old.files))
	var grams int
	var read int64
	var seen [65536]bool
	err := x.walk(ctx, &c, nil, func(tree *os.Root, name string, st stamp) bool {
		id, ok := old.ids[name]
		r := record{Name: name, Stamp: st, Kind: fallback}
		if !force && ok && dirty[name] == 0 && old.files[id].Stamp == st {
			r = old.files[id]
		} else {
			changed = true
			if read+st.Size <= maxBytes && grams < maxGrams {
				read += st.Size
				b, bin, err := readFile(tree, filepath.Base(name), st, maxFile)
				if err != nil {
					c.problem(name, err)
					return true
				}
				if bin {
					r.Kind = binaryFile
				} else {
					r.Grams = sign(b, &seen)
					if r.Grams != nil {
						r.Kind = text
					}
				}
			}
		}
		if grams+len(r.Grams) > maxGrams {
			r.Kind = fallback
			r.Grams = nil
		}
		grams += len(r.Grams)
		if r.Kind == binaryFile {
			c.Binary++
		}
		files = append(files, r)
		return true
	})
	if err != nil {
		return c, err
	}
	if !c.Complete {
		return c, errors.New("incomplete refresh; previous generation retained")
	}
	if !changed && len(files) == len(old.files) {
		return c, nil
	}
	gen := max(time.Now().UnixNano(), old.Generation+1)
	next := prepare(files, gen, 0)
	size, err := save(ctx, x.dir, next)
	if err != nil {
		c.Complete = false
		return c, err
	}
	next.DiskBytes = size
	x.mu.Lock()
	x.snap = next
	for k, v := range x.dirty {
		if v <= rev {
			delete(x.dirty, k)
		}
	}
	x.mu.Unlock()
	c.Generation = gen
	return c, nil
}

func readFile(tree *os.Root, name string, st stamp, limit int64) ([]byte, bool, error) {
	f, err := tree.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() || identity(info) != st {
		return nil, false, errors.New("file changed during read")
	}
	if st.Size > limit {
		return nil, false, errors.New("file too large")
	}
	buf := make([]byte, st.Size)
	if _, err := io.ReadFull(f, buf); err != nil {
		return nil, false, err
	}
	// Check the path, not just the open descriptor, after atomic replacement.
	current, err := tree.Lstat(name)
	if err != nil {
		return nil, false, err
	}
	if identity(current) != st {
		return nil, false, errors.New("file changed during read")
	}
	if bytes.IndexByte(buf, 0) >= 0 {
		return nil, true, nil
	}
	return buf, false, nil
}

// Hash collisions only add candidates. ASCII folding also serves exact queries.
func gram(b []byte) uint16 {
	var h uint32
	for _, v := range b[:3] {
		if v >= 'A' && v <= 'Z' {
			v += 'a' - 'A'
		}
		h = h*257 + uint32(v)
	}
	return uint16((h * 2654435761) >> 16)
}

func sign(b []byte, seen *[65536]bool) []uint16 {
	out := make([]uint16, 0, min(64, len(b)))
	for ; len(b) >= 3; b = b[1:] {
		g := gram(b)
		if !seen[g] {
			seen[g] = true
			out = append(out, g)
			if len(out) > maxPerFile {
				break
			}
		}
	}
	for _, g := range out {
		seen[g] = false
	}
	if len(out) > maxPerFile {
		return nil
	}
	return out
}
