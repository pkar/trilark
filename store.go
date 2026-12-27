package trilark

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

const maxDisk = 32 << 20

var corrupt = errors.New("invalid Trilark snapshot; rebuild recommended")

func cacheDir(root string, rootInfo fs.FileInfo, opt Options) (string, error) {
	base := opt.CacheDir
	if base == "" {
		d, err := os.UserCacheDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(d, "trilark")
	}
	abs, err := filepath.Abs(base)
	if err != nil {
		return "", err
	}
	inside := func(p string) bool { return p == root || strings.HasPrefix(p, strings.TrimSuffix(root, "/")+"/") }
	if inside(abs) {
		return "", errors.New("cache must be outside the root")
	}
	if err = os.MkdirAll(abs, 0700); err != nil {
		return "", err
	}
	abs, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	if inside(abs) {
		return "", errors.New("cache resolves inside the root")
	}
	// Lexical comparisons alone miss aliases on case-insensitive volumes.
	for p := abs; ; p = filepath.Dir(p) {
		i, err := os.Stat(p)
		if err != nil {
			return "", err
		}
		if os.SameFile(rootInfo, i) {
			return "", errors.New("cache lies inside the root")
		}
		if filepath.Dir(p) == p {
			break
		}
	}
	// Use the opened directory, not a second lookup of a replaceable path.
	// Directory timestamps change with ordinary edits and must not split caches.
	st := identity(rootInfo)
	key := sha256.Sum256([]byte(fmt.Sprintf("%d:%d:%t\x00%s\x00%s\x00%s",
		st.Dev, st.Ino, opt.Allow != nil, root, opt.PolicyKey, strings.Join(opt.Exclude, "\x00"))))
	dir := filepath.Join(abs, fmt.Sprintf("%x", key))
	if err = os.Mkdir(dir, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || !private(info) {
		return "", errors.New("unsafe cache directory")
	}
	return dir, nil
}

func private(i fs.FileInfo) bool {
	return i.Mode().Perm()&0077 == 0 && int(i.Sys().(*syscall.Stat_t).Uid) == os.Geteuid()
}

// Store per-file signatures rather than redundant inverted lists. Validate the
// envelope before decoding variable lengths or allocating posting lists.
func load(dir string) (*snapshot, error) {
	f, err := os.OpenFile(filepath.Join(dir, "tree.idx"), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !private(info) || !info.Mode().IsRegular() || info.Size() > maxDisk || info.Size() < 44 {
		return nil, corrupt
	}
	data := make([]byte, info.Size())
	if _, err = io.ReadFull(f, data); err != nil {
		return nil, err
	}
	b := data[32:]
	sum := sha256.Sum256(b)
	if !bytes.Equal(data[:32], sum[:]) || string(b[:4]) != "TL01" {
		return nil, corrupt
	}
	le := binary.LittleEndian
	gen := int64(le.Uint64(b[4:]))
	b = b[12:]
	if gen <= 0 {
		return nil, corrupt
	}
	var records []record
	total := 0
	for len(b) > 0 {
		var r record
		n, err := binary.Decode(b, le, &r.Stamp)
		if err != nil || len(b) < n+5 || len(records) >= maxEntries {
			return nil, corrupt
		}
		b = b[n:]
		r.Kind = b[0]
		l, k := int(le.Uint16(b[1:])), int(le.Uint16(b[3:]))
		b = b[5:]
		total += k
		if r.Kind > fallback || l+2*k > len(b) || k > maxPerFile || total > maxGrams {
			return nil, corrupt
		}
		r.Name = string(b[:l])
		b = b[l:]
		r.Grams = make([]uint16, k)
		for i := range r.Grams {
			r.Grams[i] = le.Uint16(b)
			b = b[2:]
		}
		records = append(records, r)
	}
	return prepare(records, gen, info.Size()), nil
}

// A directory lock bounds temporary disk use even across processes. Readers
// only open tree.idx and see either the previous or the new complete file.
func locked(dir string, fn func() error) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return err
	}
	if err = os.Remove(filepath.Join(dir, "pending")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return fn()
}

func save(ctx context.Context, dir string, s *snapshot) (int64, error) {
	le := binary.LittleEndian
	b := append(make([]byte, 32), "TL01"...)
	b = le.AppendUint64(b, uint64(s.Generation))
	for _, r := range s.files {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if len(r.Name) > 65535 || len(b)+45+len(r.Name)+len(r.Grams)*2 > maxDisk {
			return 0, errors.New("snapshot too large")
		}
		var err error
		b, err = binary.Append(b, le, r.Stamp)
		if err != nil {
			return 0, err
		}
		b = append(b, r.Kind)
		b = le.AppendUint16(b, uint16(len(r.Name)))
		b = le.AppendUint16(b, uint16(len(r.Grams)))
		b = append(b, r.Name...)
		for _, g := range r.Grams {
			b = le.AppendUint16(b, g)
		}
	}
	sum := sha256.Sum256(b[32:])
	copy(b, sum[:])
	err := locked(dir, func() error {
		tmp := filepath.Join(dir, "pending")
		f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}
		defer os.Remove(tmp)
		_, err = f.Write(b)
		if err == nil {
			err = f.Sync()
		}
		closeErr := f.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		return os.Rename(tmp, filepath.Join(dir, "tree.idx"))
	})
	return int64(len(b)), err
}

// Purge removes this policy's persisted index and resets this handle to scan mode.
// Stop other writers first.
func (x *Index) Purge() error {
	x.life.RLock()
	defer x.life.RUnlock()
	if x.closed {
		return fs.ErrClosed
	}
	x.writer <- struct{}{}
	defer func() { <-x.writer }()
	err := locked(x.dir, func() error { return os.Remove(filepath.Join(x.dir, "tree.idx")) })
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	x.mu.Lock()
	x.snap = prepare(nil, 0, 0)
	x.mu.Unlock()
	return nil
}
