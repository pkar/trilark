package trilark

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"
)

// FilterCandidates narrows the caller's current, authorized file list to
// possible matches for ANY query. It preserves input order and duplicates.
// Only Pattern, Regexp, IgnoreCase and Scan may be set. This is not a walk:
// names absent from the index (even policy skips), cached binaries, deleted
// and uncertain paths pass through for the caller to handle. No contents are
// read. Never treat returned paths as authorization or proof of existence.
// On error or incomplete coverage, use the original list instead.
func (x *Index) FilterCandidates(ctx context.Context, paths []string, queries ...Query) (Result, error) {
	var out Result
	x.life.RLock()
	defer x.life.RUnlock()
	if x.closed {
		return out, fs.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	if err := x.checkRoot(); err != nil {
		return out, err
	}
	if len(queries) == 0 || len(queries) > 64 {
		return out, errors.New("expected 1 to 64 queries")
	}
	if len(paths) > maxEntries {
		return out, errors.New("too many input paths")
	}
	s, dirty, _ := x.view()
	out.Generation = s.Generation
	out.Warning = s.Warning
	union, err := planBatch(ctx, s, queries, dirty["."] != 0)
	if err != nil {
		return out, err
	}
	out.Stats.UsedPostings = union != nil
	parents := parentCache{root: x.root}
	defer parents.close()
	budget := 8 << 20
	for _, name := range paths {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		if len(name) > 4096 || !fs.ValidPath(name) || name == "." || strings.ContainsRune(name, 0) {
			return out, fs.ErrInvalid
		}
		budget -= len(name)
		if budget < 0 {
			return out, errors.New("input path budget exceeded")
		}
		out.Visited++
		id, known := s.ids[name]
		if !known || dirty["."] != 0 || dirty[name] != 0 {
			out.Stats.Dirty++
		} else if union != nil && !union[id] && s.files[id].Kind == text {
			if parents.unchanged(name, s.files[id].Stamp) {
				out.Stats.Pruned++
				continue
			}
			out.Stats.Dirty++
		}
		out.Paths = append(out.Paths, name)
	}
	if err := x.checkRoot(); err != nil {
		return out, err
	}
	out.Complete = true
	out.Eligible = len(paths)
	out.Stats.Candidates = len(out.Paths)
	return out, nil
}

func planBatch(ctx context.Context, s *snapshot, queries []Query, allDirty bool) (candidates, error) {
	// A single unrestricted branch invalidates every negative decision.
	union := candidates{}
	for _, q := range queries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if q.Scope != "" || len(q.Include)+len(q.Exclude) != 0 || q.Context != 0 || q.Limit != 0 {
			return nil, errors.New("filter requires caller-selected paths and unbounded queries")
		}
		if _, err := q.filters(); err != nil {
			return nil, err
		}
		q.Scan = q.Scan || union == nil || allDirty
		_, ids, err := q.compile(s)
		if err != nil {
			return nil, err
		}
		if ids == nil {
			union = nil
			continue
		}
		for id := range ids {
			union[id] = true
		}
	}
	return union, nil
}

// Only stat prospective negatives. Resolve a shared parent once for adjacent
// siblings. A failed open or stat must never count as a posting miss.
type parentCache struct {
	root, sub *os.Root
	dir       string
}

func (p *parentCache) close() {
	if p.sub != nil {
		p.sub.Close()
		p.sub = nil
	}
}

func (p *parentCache) unchanged(name string, st stamp) bool {
	dir := path.Dir(name)
	if dir != p.dir {
		p.close()
		p.dir = dir
		if dir != "." {
			p.sub, _ = p.root.OpenRoot(dir)
		}
	}
	tree := p.sub
	if dir == "." {
		tree = p.root
	}
	if tree == nil {
		return false
	}
	info, err := tree.Lstat(path.Base(name))
	return err == nil && info.Mode().IsRegular() && identity(info) == st
}
