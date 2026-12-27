package trilark

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"
	"syscall"
	"unicode/utf8"
)

type rule struct {
	base               string
	parts              []string
	anchored, dir, neg bool
}

func parseRule(base, p string) (rule, error) {
	r := rule{base: base, neg: strings.HasPrefix(p, "!"), dir: strings.HasSuffix(p, "/")}
	p = strings.TrimPrefix(p, "!")
	p = strings.TrimSuffix(p, "/")
	r.anchored = strings.Contains(p, "/")
	p = strings.TrimPrefix(p, "/")
	if p == "" || strings.ContainsRune(p, 0) || len(p) > 4096 {
		return r, errors.New("invalid glob")
	}
	r.parts = strings.Split(p, "/")
	for i, part := range r.parts {
		// Git uses ! where path.Match expects ^ in a negated class.
		if strings.Contains(part, "[!") {
			var b strings.Builder
			for j := 0; j < len(part); j++ {
				b.WriteByte(part[j])
				if j+1 == len(part) {
					continue
				}
				if part[j] == '\\' {
					j++
					b.WriteByte(part[j])
				} else if part[j] == '[' && part[j+1] == '!' {
					j++
					b.WriteByte('^')
				}
			}
			part = b.String()
			r.parts[i] = part
		}
		if _, err := path.Match(part, ""); err != nil {
			return r, err
		}
	}
	return r, nil
}

func filterRule(p string) (rule, error) {
	r, err := parseRule("", p)
	if r.neg {
		return r, errors.New("negation only supported in .gitignore")
	}
	return r, err
}

func (r rule) matches(name string, dir bool) bool {
	if r.dir && !dir {
		return false
	}
	if !r.anchored {
		ok, _ := path.Match(r.parts[0], path.Base(name))
		return ok
	}
	if r.base != "" {
		name = strings.TrimPrefix(name, r.base+"/")
	}
	// A double star consumes whole components. Retry only the last star,
	// avoiding exponential backtracking on patterns with multiple stars.
	parts := strings.Split(name, "/")
	i, j, star, retry := 0, 0, -1, 0
	for j < len(parts) {
		if i < len(r.parts) {
			if r.parts[i] == "**" {
				if i+1 == len(r.parts) {
					return true
				}
				star, retry = i, j
				i++
				continue
			}
			if ok, _ := path.Match(r.parts[i], parts[j]); ok {
				i++
				j++
				continue
			}
		}
		if star < 0 {
			return false
		}
		retry++
		j = retry
		i = star + 1
	}
	return i == len(r.parts)
}

func matches(rules []rule, name string, dir bool) bool {
	for i := len(rules) - 1; i >= 0; i-- {
		if rules[i].matches(name, dir) {
			return !rules[i].neg
		}
	}
	return false
}

func (x *Index) ignores(tree *os.Root, dir string, rules []rule, budget *int64) ([]rule, error) {
	const name = ".gitignore"
	info, err := tree.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return rules, nil
	}
	if err != nil {
		return nil, err
	}
	if x.allow != nil && !x.allow(path.Join(dir, name), false) {
		return nil, errors.New("ignore policy file denied")
	}
	if !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 {
		return nil, errors.New("unsafe .gitignore")
	}
	if info.Size() > *budget {
		return nil, errors.New("ignore byte budget exhausted")
	}
	*budget -= info.Size()
	data, bin, err := readFile(tree, name, identity(info), 128<<10)
	if err != nil {
		return nil, err
	}
	if bin || !utf8.Valid(data) {
		return nil, errors.New("invalid .gitignore")
	}
	for _, line := range strings.Split(strings.TrimPrefix(string(data), "\ufeff"), "\n") {
		line = strings.TrimSuffix(line, "\r")
		for strings.HasSuffix(line, " ") && !strings.HasSuffix(line, "\\ ") {
			line = line[:len(line)-1]
		}
		if line == "" || line == "/" || line == "!" || strings.HasPrefix(line, "#") {
			continue
		}
		r, err := parseRule(dir, line)
		if err != nil {
			return nil, err
		}
		rules = append(rules, r)
		if len(rules) > 4096 {
			return nil, errors.New("too many ignore rules")
		}
	}
	return rules, nil
}
