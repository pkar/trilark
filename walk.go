package trilark

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"
)

func protected(base string) bool {
	name := strings.ToLower(base)
	switch name {
	case ".git", ".hg", ".svn", ".trilark", ".ssh", ".gnupg", ".aws", ".azure",
		".kube", ".docker", ".config", ".netrc", ".npmrc", ".pypirc", ".git-credentials",
		".schain", ".env", ".envrc", ".secrets", ".htpasswd", ".authinfo", ".terraform",
		"terraform.tfstate", "terraform.tfstate.backup", "credentials", "secrets",
		"id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", ".password-store":
		return true
	}
	for _, prefix := range []string{".env.", ".schain.", "credentials.", "secrets.", "service-account.", ".git-credentials."} {
		if strings.HasPrefix(name, prefix) {
			return true
		}
	}
	switch path.Ext(name) {
	case ".pem", ".key", ".p12", ".pfx", ".jks", ".keystore", ".p8", ".ppk":
		return true
	}
	return false
}

type filters struct {
	scope            string
	include, exclude []rule
}

func (f *filters) allows(name string, dir bool) bool {
	if f == nil {
		return true
	}
	if f.scope != "" && name != f.scope && !strings.HasPrefix(name, f.scope+"/") && !(dir && strings.HasPrefix(f.scope, name+"/")) {
		return false
	}
	return !matches(f.exclude, name, dir) && (dir || len(f.include) == 0 || matches(f.include, name, false))
}

// walk never relies on the snapshot's path list, even on a posting miss.
func (x *Index) walk(ctx context.Context, c *Coverage, filter *filters, visit func(*os.Root, string, stamp) bool) error {
	if err := x.checkRoot(); err != nil {
		c.Complete = false
		return err
	}
	left := maxEntries
	ignoreBytes := int64(8 << 20)
	var descend func(*os.Root, string, []rule) bool
	descend = func(tree *os.Root, dir string, inherited []rule) bool {
		if ctx.Err() != nil {
			return false
		}
		f, err := tree.OpenFile(".", os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
		if err != nil {
			c.problem(dir, err)
			return true
		}
		start, err := f.Stat()
		if err != nil {
			f.Close()
			c.problem(dir, err)
			return true
		}
		var names []string
		for {
			batch, err := f.Readdirnames(min(1024, left+1))
			left -= len(batch)
			if left < 0 {
				f.Close()
				c.truncate()
				return false
			}
			names = append(names, batch...)
			if err == io.EOF {
				break
			}
			if err != nil {
				f.Close()
				c.problem(dir, err)
				return true
			}
			if ctx.Err() != nil {
				f.Close()
				return false
			}
		}
		f.Close()
		rules, err := x.ignores(tree, dir, inherited, &ignoreBytes)
		if err != nil {
			c.problem(path.Join(dir, ".gitignore"), err)
			return true
		}
		slices.Sort(names)
		for _, base := range names {
			if ctx.Err() != nil {
				return false
			}
			c.Visited++
			if protected(base) {
				c.Protected++
				continue
			}
			name := path.Join(dir, base)
			if !utf8.ValidString(name) || len(name) > 4096 {
				c.problem(dir, errors.New("unsupported path"))
				continue
			}
			info, err := tree.Lstat(base)
			if err != nil {
				c.problem(name, err)
				continue
			}
			isDir := info.IsDir()
			if x.allow != nil && !x.allow(name, isDir) {
				c.Protected++
				continue
			}
			if !filter.allows(name, isDir) {
				continue
			}
			if matches(x.exclude, name, isDir) || matches(rules, name, isDir) {
				c.Ignored++
				continue
			}
			if info.Mode()&os.ModeSymlink != 0 {
				c.Symlinks++
				continue
			}
			if isDir {
				// Pin the directory once. Re-resolving all parents per file is
				// costly and could redirect a sibling read during a rename.
				sub, err := tree.OpenRoot(base)
				if err != nil {
					c.problem(name, err)
					continue
				}
				current, err := sub.Stat(".")
				if err != nil || !os.SameFile(info, current) {
					sub.Close()
					c.problem(name, errors.New("directory changed during traversal"))
					continue
				}
				more := descend(sub, name, rules)
				sub.Close()
				if !more {
					return false
				}
				continue
			}
			// A second name can alias a protected file outside the tree.
			if !info.Mode().IsRegular() || info.Sys().(*syscall.Stat_t).Nlink != 1 {
				c.Protected++
				continue
			}
			if info.Size() > maxFile {
				c.Oversized++
				continue
			}
			c.Eligible++
			if !visit(tree, name, identity(info)) {
				return false
			}
		}
		// A newly created entry may not have appeared in this listing.
		end, err := tree.Stat(".")
		if err != nil {
			c.problem(dir, err)
		} else if identity(start) != identity(end) {
			c.problem(dir, errors.New("directory changed during traversal"))
		}
		return true
	}
	descend(x.root, ".", nil)
	if err := ctx.Err(); err != nil {
		c.Complete = false
		return err
	}
	if err := x.checkRoot(); err != nil {
		c.Complete = false
		return err
	}
	return nil
}
