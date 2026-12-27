# Using Trilark

## CLI

`trilark --version` prints the build version without opening a working tree.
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

### Candidate coverage

Use `Candidates(ctx, q)` when the library's file policy is the intended search
universe. It walks live names, applies filters and returns `Result.Paths`.
It reads ignore files, not candidate bodies. The default limit is 100 paths,
not 100 matches. Check the error and `Complete` before relying on absence.
Even a complete result can omit cached binaries, ignored files, links and
protected names. Never intersect it with a wider caller selection.

If your application already enumerates files, pass its current authorized
selection to `FilterCandidates` instead. This example keeps the original list
for unsupported requests, unavailable postings and incomplete results:

```go
func narrow(ctx context.Context, idx *trilark.Index, paths []string) ([]string, error) {
    r, err := idx.FilterCandidates(ctx, paths,
        trilark.Query{Pattern: "HandleRequest"},
        trilark.Query{Pattern: `Serve\w+`, Regexp: true, IgnoreCase: true},
    )
    if ctx.Err() != nil {
        return nil, ctx.Err()
    }
    if errors.Is(err, trilark.ErrRootChanged) {
        return nil, err // reauthorize before any more reads
    }
    if err != nil || !r.Complete || !r.Stats.UsedPostings {
        return paths, nil
    }
    return r.Paths, nil
}
```

- This filter returns the ordered union of possible matches for any query,
  preserving duplicates. It checks current metadata only for prospective
  negatives. It reads no file bodies or ignore rules. It cannot discover files
  missing from the input. Enumerate on each request, including untracked files.
- `Complete` covers only the supplied list. The filter removes only indexed text
  with unchanged metadata that cannot match any query. Unknown, unindexed,
  explicitly dirty, binary, vanished and uncertain paths pass through. A short
  or broad branch can make the whole list necessary. `Stats.Dirty` counts
  observed uncertainty, not all changes. No proof of existence is implied.
- Supply 1 to 64 queries with only `Pattern`, `Regexp`, `IgnoreCase` or `Scan`
  set. Pass at most 100,000 valid UTF-8 root-relative file paths, slash-separated,
  at most 4,096 bytes each and 8 MiB total. No implicit result limit applies.
  On error discard partial output. If your matcher transforms text, expands
  patterns or uses different folding semantics, scan unless the supplied query
  is a proven superset. Preserve any skip and read accounting separately.
- Neither API grants read access. Check authorization and verify current bytes
  through your own reader before reporting matches. Apply match limits after
  verification. A later write can race a completed metadata check.

### Multiple roots

Use one `*Index` per authorized canonical directory, filesystem identity and
compatible policy. The caller owns the handle and watcher. `Open` does not
pool handles. To check that a directory hasn't been replaced since it was
approved, pass its `os.Stat` or open directory's `Stat` result as
`Options.ExpectedRoot`. `Open` compares it with the directory it actually
opened using `os.SameFile` before accessing the cache. A mismatch returns
`ErrRootChanged`. This checks identity, not permission or containment. Resolve
and authorize the exact path separately. Don't rely on inode numbers as
permanent identities after deletion or remounting.

For a tree with independent roots at `ui/widget` and `lib/widget`, open each
with its own policy. To cover loose files in the enclosing tree without
walking either child twice, open the enclosing tree with a directory filter:

```go
children := map[string]bool{"ui/widget": true, "lib/widget": true}
outer, err := trilark.Open(root, trilark.Options{
    CacheDir: cache, ExpectedRoot: approvedInfo, PolicyKey: policyID,
    Allow: func(name string, dir bool) bool {
        return !(dir && children[name]) && permitted(name, dir)
    },
})
```

Keep the boundary set immutable and include it in `policyID` along with the
access rules. Reopen with a new policy when boundaries change. `Allow` sees
literal paths, so directory names containing glob characters are safe. For
fixed patterns, `Exclude: []string{"/ui/widget/", "/lib/widget/"}` also prunes
both directories. Git metadata is skipped, not used for discovery. A child
walk starts its own ignore rules; enforce any inherited restrictions yourself.

Partition the live authorized selection by root before `FilterCandidates`.
Pass `README.md` to each child separately and restore its relative prefix when
combining results. A parent filter does not remove paths under a pruned child
from the input. For a narrower request supply only its allowed paths. Neither
handle reuse nor a path prefix grants access to a parent or sibling. Coverage,
limits and invalidations apply per handle. Fall back to current authorized
reads for any uncertain root and enforce combined result limits in the caller.

### Index lifetime

`Open` loads an existing generation or uses scan mode (generation 0). It does
not start goroutines. Check `Status().Warning` for cache read failures. For a
long-lived application, authorize the exact root before opening it. Use
`Options.Exclude` for fixed exclusions and `Options.Allow` for stricter file
and directory rules on walks. The callback must be fast, concurrency-safe and
non-reentrant. It can deny access after metadata inspection but before a file
body is read or a directory entered. Denying a required `.gitignore` blocks
that subtree with incomplete coverage. Supply a nonempty `PolicyKey` for a
callback, change it when the policy changes and never share a handle across
permission boundaries. `FilterCandidates` does not apply these rules to the
input: even a denied name can pass through if the caller supplies it.

Run one blocking `Watch` per active root and policy. It refreshes immediately,
then waits after each pass. Use a separate context from any individual query:

```go
watchCtx, stop := context.WithCancel(ctx)
done := make(chan error, 1)
go func() { done <- idx.Watch(watchCtx, 30*time.Second, notify) }()
// Serve concurrent requests. At shutdown, stop accepting new requests.
stop()
watchErr := <-done // normally context.Canceled; handle other errors
closeErr := idx.Close()
```

`notify` has type `func(trilark.Coverage, error)` and runs synchronously
outside locks. A nil callback stops on the first failure. Otherwise transient
failures are reported and retried. Handle early returns from `Watch` too.
`ErrRootChanged` stops the watch even with a callback. Stop using this handle
and reauthorize before reopening. To suspend polling, cancel and join the watch;
restart with a fresh context. `Close` is idempotent, wakes a sleeping watcher
with `fs.ErrClosed` and waits for active reads and builds, not callbacks.
Stop writers before `Purge`, and purge before closing. For offline eviction,
use a dedicated private cache base per root and policy and track last use in
the caller. Snapshot modification time measures publication, not usage.

`Refresh` and `Rebuild` serialize; waiting for another build is cancellable.
Readers hold immutable snapshots and can run concurrently with either build.
Cancellation is cooperative between entries, reads, lines and serialization
steps, not inside a syscall, callback or regexp. `Rebuild` forces a fresh pass.

After a completed write, delete or undo, call `idx.Invalidate("src/foo.go")`
before the next request. Invalidate both names for a rename. Use `Invalidate(".")`
for directory changes, unknown paths or a lost batch of events. File invalidation
is exact, not recursive. Notifications are in-memory and local to the handle.
An overlapping query may have captured an earlier view. Refresh retires only
invalidations observed at its start and only after successful publication.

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
