package trilark

import (
	"bytes"
	"errors"
	"regexp"
	"regexp/syntax"
	"unicode"
	"unicode/utf8"
)

// nil means any file, unlike an empty (but non-nil) posting set.
type candidates map[int]bool

type planner struct {
	s         *snapshot
	remaining int
}

func (p *planner) literal(b []byte) candidates {
	if len(b) < 3 || p.s == nil {
		return nil
	}
	var rare []int
	for ; len(b) >= 3; b = b[1:] {
		list := p.s.posts[gram(b)]
		if len(list) == 0 {
			return candidates{}
		}
		if rare == nil || len(list) < len(rare) {
			rare = list
		}
	}
	// Common postings cost more to materialize than to skip.
	if len(rare)*2 > len(p.s.files) || len(rare) > p.remaining {
		return nil
	}
	p.remaining -= len(rare)
	ids := make(candidates, len(rare))
	for _, id := range rare {
		ids[id] = true
	}
	return ids
}

func (p *planner) plan(re *syntax.Regexp) candidates {
	switch re.Op {
	case syntax.OpLiteral:
		// A regexp RuneError can match a single invalid byte. Under folding, even
		// ASCII K and S have non-ASCII equivalents. Keep only safe literal runs.
		var best candidates
		start := 0
		for i := 0; i <= len(re.Rune); i++ {
			if i < len(re.Rune) {
				r := re.Rune[i]
				if r != utf8.RuneError && (re.Flags&syntax.FoldCase == 0 || asciiFold(r)) {
					continue
				}
			}
			ids := p.literal([]byte(string(re.Rune[start:i])))
			if ids != nil && (best == nil || len(ids) < len(best)) {
				best = ids
			}
			start = i + 1
		}
		return best
	case syntax.OpCapture, syntax.OpPlus:
		return p.plan(re.Sub[0])
	case syntax.OpRepeat:
		if re.Min > 0 {
			return p.plan(re.Sub[0])
		}
	case syntax.OpConcat:
		var best candidates
		for _, sub := range re.Sub {
			ids := p.plan(sub)
			if ids != nil && (best == nil || len(ids) < len(best)) {
				best = ids
			}
		}
		return best
	case syntax.OpAlternate:
		union := candidates{}
		for _, sub := range re.Sub {
			ids := p.plan(sub)
			if ids == nil {
				return nil
			}
			for id := range ids {
				union[id] = true
			}
		}
		return union
	}
	return nil
}

func asciiFold(r rune) bool {
	for f := r; ; {
		if f > unicode.MaxASCII {
			return false
		}
		f = unicode.SimpleFold(f)
		if f == r {
			return true
		}
	}
}

func (q Query) compile(s *snapshot) (func([]byte) bool, candidates, error) {
	if q.Scan || s.Generation == 0 {
		s = nil
	}
	p := planner{s: s, remaining: 200000}
	if !q.Regexp && !q.IgnoreCase {
		needle := []byte(q.Pattern)
		return func(line []byte) bool { return bytes.Contains(line, needle) }, p.literal(needle), nil
	}
	expr := q.Pattern
	if !q.Regexp {
		expr = regexp.QuoteMeta(expr)
	}
	if q.IgnoreCase {
		expr = "(?i)" + expr
	}
	re, err := regexp.Compile(expr)
	if err != nil {
		return nil, nil, errors.New("invalid regular expression or UTF-8")
	}
	if s == nil {
		return re.Match, nil, nil
	}
	tree, err := syntax.Parse(expr, syntax.Perl)
	if err != nil {
		return re.Match, nil, nil
	}
	return re.Match, p.plan(tree), nil
}
