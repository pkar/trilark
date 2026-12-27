package trilark

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"
)

// Query matches lines. Scope is a root-relative file or subtree. Limit defaults
// to 100 matching lines (paths for Candidates); Context is 0 to 10 lines.
type Query struct {
	Pattern, Scope     string
	Include, Exclude   []string
	Limit, Context     int
	Regexp, IgnoreCase bool
	Scan               bool // Force content scanning even for apparently unchanged files.
}

// Stats separates enumeration from posting candidates and actual content I/O.
type Stats struct {
	UsedPostings                    bool
	Candidates, Dirty, Read, Pruned int
	Bytes                           int64
}

// Match represents one matching line, with a one-based line number.
type Match struct {
	Path          string
	Line          int
	Text          string
	Before, After []string
}

// Result contains either verified matches or conservative candidate paths.
type Result struct {
	Coverage
	Warning string `json:",omitempty"`
	Stats   Stats
	Matches []Match  `json:",omitempty"`
	Paths   []string `json:",omitempty"`
}

// Search verifies each candidate on disk. Check Complete even when err is nil.
func (x *Index) Search(ctx context.Context, q Query) (Result, error) { return x.run(ctx, q, false) }

// Candidates returns a superset without reading candidate contents, so callers
// can apply their own checks before opening files. Dirty files may be binary.
func (x *Index) Candidates(ctx context.Context, q Query) (Result, error) { return x.run(ctx, q, true) }

func (q Query) filters() (*filters, error) {
	if q.Pattern == "" || len(q.Pattern) > 16384 || q.Limit < 0 || q.Limit > 100000 || q.Context < 0 || q.Context > 10 {
		return nil, errors.New("invalid pattern length, limit or context")
	}
	scope := strings.TrimSuffix(q.Scope, "/")
	if scope == "." {
		scope = ""
	}
	if scope != "" && !fs.ValidPath(scope) || q.Scope == "/" {
		return nil, errors.New("invalid scope")
	}
	f := &filters{scope: scope}
	for _, p := range q.Include {
		r, e := filterRule(p)
		if e != nil {
			return nil, e
		}
		f.include = append(f.include, r)
	}
	for _, p := range q.Exclude {
		r, e := filterRule(p)
		if e != nil {
			return nil, e
		}
		f.exclude = append(f.exclude, r)
	}
	return f, nil
}

func (x *Index) run(ctx context.Context, q Query, paths bool) (Result, error) {
	var out Result
	x.life.RLock()
	defer x.life.RUnlock()
	if x.closed {
		return out, fs.ErrClosed
	}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	filter, err := q.filters()
	if err != nil {
		return out, err
	}
	if q.Limit == 0 {
		q.Limit = 100
	}
	s, dirty, _ := x.view()
	out.Generation = s.Generation
	out.Warning = s.Warning
	match, planned, err := q.compile(s)
	if err != nil {
		return out, err
	}
	out.Complete = true
	out.Stats.UsedPostings = planned != nil
	budget := 8 << 20
	var attempted int64
	err = x.walk(ctx, &out.Coverage, filter, func(tree *os.Root, name string, st stamp) bool {
		id, ok := s.ids[name]
		if !ok || dirty["."] != 0 || dirty[name] != 0 || s.files[id].Stamp != st {
			out.Stats.Dirty++
		} else if !q.Scan {
			switch s.files[id].Kind {
			case binaryFile:
				out.Binary++
				return true
			case text:
				if planned != nil && !planned[id] {
					out.Stats.Pruned++
					return true
				}
			}
		}
		out.Stats.Candidates++
		if paths {
			budget -= len(name)
			if len(out.Paths) == q.Limit || budget < 0 {
				out.truncate()
				return false
			}
			out.Paths = append(out.Paths, name)
			return true
		}
		attempted += st.Size
		if attempted > maxBytes {
			out.truncate()
			return false
		}
		out.Stats.Read++
		b, bin, e := readFile(tree, path.Base(name), st, maxFile)
		if e != nil {
			out.problem(name, e)
			return true
		}
		out.Stats.Bytes += st.Size
		if bin {
			out.Binary++
			return true
		}
		var before [10][]byte
		n := 0
		line := 0
		for len(b) > 0 {
			if ctx.Err() != nil {
				return false
			}
			line++
			var text []byte
			text, b, _ = bytes.Cut(b, []byte{'\n'})
			if match(text) {
				if len(out.Matches) == q.Limit {
					out.truncate()
					return false
				}
				m := Match{Path: name, Line: line, Text: string(text)}
				budget -= len(name) + len(text)
				for _, v := range before[:n] {
					m.Before = append(m.Before, string(v))
					budget -= len(v)
				}
				rest := b
				for len(rest) > 0 && len(m.After) < q.Context {
					v, tail, _ := bytes.Cut(rest, []byte{'\n'})
					rest = tail
					m.After = append(m.After, string(v))
					budget -= len(v)
				}
				if budget < 0 {
					out.truncate()
					return false
				}
				out.Matches = append(out.Matches, m)
			}
			if q.Context > 0 {
				if n == q.Context {
					copy(before[:], before[1:n])
					n--
				}
				before[n] = text
				n++
			}
		}
		return true
	})
	if out.Oversized > 0 {
		out.Complete = false
	}
	return out, err
}
