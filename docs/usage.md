# Using Trilark

## CLI

Commands default to the current directory. Put flags before arguments and use
`--` before a pattern starting with `-`. `trilark COMMAND -h` lists flags.

```sh
trilark index .                  # build or refresh
trilark watch -interval 3s .     # refresh now and periodically until interrupted
trilark status .                 # last published generation, not a freshness check
trilark rebuild .                # reread even files with identical metadata
trilark purge .                  # remove this cache; stop writers first
```

Every command takes `-root DIR`, `-cache DIR` (trusted external cache base),
`-omit GLOB` (repeatable build policy) and `-json`. The non-search commands
also accept a positional root, overriding `-root`. Use the same cache, root and
ordered omit list across commands. Purge is silent. Watch prints a report on
its first pass, changes of generation and failures. It retries after errors.
The default delay after a pass is 2s, minimum 100ms.

```sh
trilark search -root . -scope internal -include '*.go' -exclude '*_test.go' 'New('
trilark search -re -i -C 2 -limit 20 'request(Id|Key)?'
trilark search -json -candidates 'HandleRequest'
trilark search -scan -- '-unusual'
```

Search takes exactly one nonempty pattern. Defaults are literal, case-sensitive,
100 matching lines and no context. `-re` selects Go regexp syntax. `-i` uses
Unicode simple folding, not normalization. Matches never cross LF. Lines are
numbered from 1, retain CR, and appear once per matching line, regardless of
occurrence count. A terminal LF doesn't create a phantom line. Context may
overlap across matches. Plain output uses `path:line:text` and `-` separators
for context. Use JSON for untrusted output or filenames containing delimiters;
Go's JSON encoder replaces malformed UTF-8 with U+FFFD.

`-scope` selects an exact root-relative path and its descendants. `-include`
and `-exclude` take repeatable globs, not regexps. Includes select files by
union; excludes win, and can prune directories. For example, `src/**` matches
files under `src`, `*.go` applies at any depth and `/main.go` only at the root.
Query filters cannot restore anything removed by build policy or ignore rules.
`-scan` bypasses cached text and binary decisions. `-candidates` outputs
unverified paths instead of matching lines; `-limit` then counts paths.

Search exit codes: 0 for complete results, 1 for a complete miss and 2 for an
error or partial results. With `-json`, a successful search operation writes
one `Result`, including when its exit code is 1 or it returned partial results.
Invalid arguments and other fatal errors go to stderr. Status encodes `Status`;
index, rebuild and watch encode `{Status, Coverage}` per report, adding
`Error` on failure. Treat
`Generation` as an opaque 64-bit integer, not a floating point number.

## Go API

Import `github.com/pkar/trilark`. A process typically holds one `*Index` per
root and policy. It is safe to search while refreshing.

```go
func find(ctx context.Context, root string) ([]trilark.Match, error) {
    idx, err := trilark.Open(root, trilark.Options{Exclude: []string{"vendor/"}})
    if err != nil {
        return nil, err
    }
    defer idx.Close()
    if _, err := idx.Refresh(ctx); err != nil {
        return nil, err
    }
    r, err := idx.Search(ctx, trilark.Query{
        Pattern: "HandleRequest", Include: []string{"*.go"}, Context: 1,
    })
    if err != nil {
        return nil, err
    }
    if !r.Complete {
        return r.Matches, fmt.Errorf("partial search: %+v", r.Coverage)
    }
    return r.Matches, nil
}
```

`Open` loads an existing generation or uses scan mode (generation 0). Check
`Status().Warning` or `Result.Warning` for cache read failures. `Refresh` is
optional for correctness on supported filesystems. `Rebuild` forces a fresh
pass. After writing a file, call `idx.Invalidate("src/foo.go")` before the next
query. Use `idx.Invalidate(".")` for a lost batch of events. This notification
is local to the handle. A successful refresh retires only the invalidations it
observed at the start of the build.

`Watch(ctx, interval, notify)` blocks. Run it in a goroutine and handle the
returned error. With no callback it stops on a refresh error. With a callback
it reports each pass outside locks and retries. Cancel the context and wait
for your goroutine on shutdown. `Close` is idempotent; it waits for active
searches/builds, not application callbacks. Cancellation is cooperative between
entries, reads, lines and serialization steps, not inside a syscall or regexp.

`Candidates(ctx, query)` returns `Result.Paths`. Check the error and
`Complete` before relying on the set. No candidate body needs to be read, but
`.gitignore` files are read as policy. Reapply your own access checks, open
paths relative to a confined root and verify current bytes, including binary
checks. Paths are not authorization or pinned file descriptors. Use `Options.Exclude`
for files that must never enter the index, not just a query filter.

## Reading coverage

- Traversal is sorted by name within each directory, depth first. The result
  refers to a snapshot generation plus live changes. `Visited` counts encountered
  entries; skipped directories count once, not once per descendant. `Eligible`
  counts in-policy regular files within the size limit before binary checks.
- `Ignored`, `Protected`, `Symlinks` and `Binary` are policy skips. Candidate
  mode knows only cached binary decisions. `Oversized` counts files over 2 MiB.
  Refresh can publish without them, but they make a search incomplete.
- `ErrorCount` and up to 32 `Errors` describe traversal or read failures.
  `Complete` is false on such failures. `Truncated` signals a traversal, read,
  output or result limit, not merely reaching the last allowed match. Counts
  describe only the work performed. Check the returned error separately.
- `Stats.UsedPostings` means a narrowing plan was available. `Pruned` counts
  files ruled out by postings. `Dirty` includes new, changed and invalidated
  files. `Candidates` counts files selected before verification (including
  a possible limit probe), `Read` counts body read attempts and `Bytes` counts
  successfully read body bytes. Policy and cache I/O are not included.
- A pattern is at most 16 KiB. `Limit` is 1 to 100,000 (zero selects 100);
  `Context` is 0 to 10. A traversal allows 100,000 directory entries, 512 MiB
  of attempted body reads and 8 MiB of returned path, match and context bytes
  before encoding. These are fixed safety bounds, not pagination. Narrow the
  root or scope, or adjust filters, if coverage is incomplete.
