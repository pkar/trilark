// Command trilark builds and searches a private working-tree index.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/pkar/trilark"
)

var version = "dev"

const usage = `usage: trilark --version
       trilark {index|rebuild|status|watch|purge} [flags] [directory]
       trilark search [flags] pattern
Use trilark COMMAND -h for flags.`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := run(ctx, os.Args[1:], os.Stdout, os.Stderr)
	stop()
	os.Exit(code)
}

func run(ctx context.Context, args []string, out, diag io.Writer) int {
	fail := func(err error) int { fmt.Fprintln(diag, "trilark:", err); return 2 }
	if len(args) == 0 {
		fmt.Fprintln(diag, usage)
		return 2
	}
	cmd := args[0]
	if cmd == "--version" && len(args) == 1 {
		fmt.Fprintln(out, "trilark", version)
		return 0
	}
	if cmd == "help" || cmd == "-h" || cmd == "--help" {
		fmt.Fprintln(out, usage)
		return 0
	}
	f := flag.NewFlagSet(cmd, flag.ContinueOnError)
	f.SetOutput(diag)
	root := f.String("root", ".", "working-tree root")
	jsonMode := f.Bool("json", false, "emit JSON (one object per watch update)")
	var opt trilark.Options
	var q trilark.Query
	var paths bool
	var interval time.Duration
	f.StringVar(&opt.CacheDir, "cache", "", "trusted external cache directory")
	list := func(dst *[]string) func(string) error {
		return func(s string) error { *dst = append(*dst, s); return nil }
	}
	f.Func("omit", "exclude from index and search (repeatable glob)", list(&opt.Exclude))
	switch cmd {
	case "search":
		f.BoolVar(&q.Regexp, "re", false, "Go regular expression")
		f.BoolVar(&q.IgnoreCase, "i", false, "ignore case")
		f.BoolVar(&q.Scan, "scan", false, "ignore cached signatures")
		f.BoolVar(&paths, "candidates", false, "print unverified candidate paths only")
		f.StringVar(&q.Scope, "scope", "", "file or subtree")
		f.IntVar(&q.Limit, "limit", 100, "maximum matching lines or paths")
		f.IntVar(&q.Context, "C", 0, "lines of context (0-10)")
		f.Func("include", "include files matching glob (repeatable)", list(&q.Include))
		f.Func("exclude", "exclude glob (repeatable)", list(&q.Exclude))
	case "watch":
		f.DurationVar(&interval, "interval", 2*time.Second, "delay between refreshes")
	case "index", "status", "rebuild", "purge":
	default:
		fmt.Fprintln(diag, usage)
		return 2
	}
	f.Usage = func() { fmt.Fprintln(diag, usage); f.PrintDefaults() }
	if err := f.Parse(args[1:]); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if f.NArg() > 1 || cmd == "search" && f.NArg() != 1 {
		f.Usage()
		return 2
	}
	if cmd == "search" {
		q.Pattern = f.Arg(0)
	} else if f.NArg() == 1 {
		*root = f.Arg(0)
	}
	x, err := trilark.Open(*root, opt)
	if err != nil {
		return fail(err)
	}
	defer x.Close()
	enc := json.NewEncoder(out)
	report := func(c trilark.Coverage, err error) error {
		s := x.Status()
		if *jsonMode {
			var message string
			if err != nil {
				message = err.Error()
			}
			return enc.Encode(struct {
				Status   trilark.Status
				Coverage trilark.Coverage
				Error    string `json:",omitempty"`
			}{s, c, message})
		} else {
			_, writeErr := fmt.Fprintf(out, "generation=%d indexed=%d binary=%d unindexed=%d bytes=%d ignored=%d protected=%d oversized=%d symlinks=%d\n", s.Generation, s.Indexed, s.Binary, s.Unindexed, s.DiskBytes, c.Ignored, c.Protected, c.Oversized, c.Symlinks)
			if writeErr != nil {
				return writeErr
			}
			if s.Warning != "" {
				fmt.Fprintln(diag, s.Warning)
			}
			for _, e := range c.Errors {
				fmt.Fprintln(diag, e)
			}
		}
		if err != nil {
			fail(err)
		}
		return nil
	}
	switch cmd {
	case "search":
		var r trilark.Result
		if paths {
			r, err = x.Candidates(ctx, q)
		} else {
			r, err = x.Search(ctx, q)
		}
		if err != nil {
			return fail(err)
		}
		if *jsonMode {
			if e := enc.Encode(r); e != nil {
				return fail(e)
			}
		} else {
			for _, p := range r.Paths {
				fmt.Fprintln(out, p)
			}
			for _, m := range r.Matches {
				for i, v := range m.Before {
					fmt.Fprintf(out, "%s-%d-%s\n", m.Path, m.Line-len(m.Before)+i, v)
				}
				fmt.Fprintf(out, "%s:%d:%s\n", m.Path, m.Line, m.Text)
				for i, v := range m.After {
					fmt.Fprintf(out, "%s-%d-%s\n", m.Path, m.Line+i+1, v)
				}
			}
			if r.Warning != "" {
				fmt.Fprintln(diag, r.Warning)
			}
			if !r.Complete {
				fmt.Fprintf(diag, "incomplete search: truncated=%t oversized=%d %s\n", r.Truncated, r.Oversized, strings.Join(r.Errors, "; "))
			}
		}
		if !r.Complete {
			return 2
		}
		if len(r.Paths)+len(r.Matches) == 0 {
			return 1
		}
	case "watch":
		var last int64
		watchCtx, cancel := context.WithCancel(ctx)
		defer cancel()
		var writeErr error
		err = x.Watch(watchCtx, interval, func(c trilark.Coverage, e error) {
			if c.Generation != last || e != nil {
				if writeErr = report(c, e); writeErr != nil {
					cancel()
				}
				last = c.Generation
			}
		})
		if writeErr != nil {
			return fail(writeErr)
		}
		if err != nil && !errors.Is(err, context.Canceled) {
			return fail(err)
		}
	case "index", "rebuild":
		var c trilark.Coverage
		if cmd == "index" {
			c, err = x.Refresh(ctx)
		} else {
			c, err = x.Rebuild(ctx)
		}
		if e := report(c, err); e != nil {
			return fail(e)
		}
		if err != nil {
			return 2
		}
	case "purge":
		if e := x.Purge(); e != nil {
			return fail(e)
		}
	case "status":
		s := x.Status()
		if *jsonMode {
			if e := enc.Encode(s); e != nil {
				return fail(e)
			}
		} else {
			fmt.Fprintf(out, "generation=%d files=%d indexed=%d binary=%d unindexed=%d bytes=%d\n", s.Generation, s.Files, s.Indexed, s.Binary, s.Unindexed, s.DiskBytes)
			if s.Warning != "" {
				fmt.Fprintln(diag, s.Warning)
			}
		}
	}
	return 0
}
