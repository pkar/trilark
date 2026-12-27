# Index design

## File policy

Trilark walks the selected directory, not the Git index. It never runs a hook,
loads a repository configuration program or invokes another executable. All
paths in results and filters are slash-separated relative to the root. The
root is resolved once. Directory handles are confined with `os.Root` and
checked against the enumerated directory identity. Symlinks, multiply linked
files and non-regular files are skipped. A NUL anywhere marks a binary file.

`protected` in `walk.go` lists the case-insensitive basename, prefix and suffix
checks. They cover Git and other VCS metadata, `.trilark`, common credential
locations, environment files, key formats and Terraform state. These are
name-based safeguards, not secret detection. Use explicit build exclusions for
additional sensitive paths. Use a trusted working directory on a local disk;
this isn't a sandbox for arbitrary mounts or hostile concurrent mutations.

Nested `.gitignore` rules apply to tracked and untracked files alike. Rules
are relative to their own directory. Last matching rule wins; an excluded
parent is not traversed. Supports comments, escaping, `!` negation, anchored
paths, directory suffixes, component globs (`*`, `?`, classes) and whole
`**` components. This is a subset, not Git's complete wildmatch engine:
component matching uses Go `path.Match`, is case-sensitive and doesn't support
POSIX named character classes. No global or `.git/info/exclude` rules are read.
Caller globs use the same matching syntax without negation. Ignore files
must be regular, readable UTF-8 up to 128 KiB. A traversal reads at most 8 MiB
of ignore files, with up to 4,096 active rules. Invalid or unreadable policy
blocks traversal of that directory and makes coverage incomplete.

## Planning and verification

The index maps ASCII-folded three-byte windows to 16-bit buckets. A collision
can add a false positive, never remove a candidate. Each file contributes at
most one posting per bucket. A literal uses its shortest posting list, or none
if that list covers more than half the files. An absent bucket rules out all
unchanged indexed text. Short queries and common terms scan instead.

For regexps, the syntax tree provides required literal runs. Concatenation
needs only one necessary condition. Alternatives union the branch candidates;
if a branch cannot narrow safely the union becomes unrestricted. Optional
subexpressions imply no required grams. Folded runs exclude non-ASCII fold
cycles (including K and S); regexp U+FFFD is unsafe because invalid bytes can
also match it. Planning stops materializing lists beyond a 200,000-posting
budget. The matcher always checks candidate lines, not the index's signatures.

## Freshness and persistence

`Search` and `Candidates` enumerate live names and compare device, inode,
size, mtime and ctime against the immutable snapshot. Neither trusts its name list
on a miss. Changed, explicitly dirty, new and unindexed paths bypass postings;
deleted paths disappear. This handles tree changes on checkout and across
restart without a file event stream. Watch is periodic full reconciliation,
not a native event watcher. Overflow of the 4,096-path invalidation overlay
forces full scanning until refresh. The tradeoff is metadata cost on every
tree lookup, including misses. `FilterCandidates` instead uses the caller's
live list and checks metadata for paths it could prune, once per batch rather
than once per pattern. Neither mode depends on the watcher being up to date.

No query freezes the filesystem. A file read checks identity before reading
and checks the name again afterward. Detected directory changes and read
races produce incomplete coverage. A change after its path was inspected may
not appear until the next call. Use local filesystems with reliable change
metadata. If two distinct writes can have identical metadata (coarse or stale
clocks), use `Scan`, explicit invalidation or `Rebuild`. Walks and batch
filters check the canonical root's identity at entry and exit. If that path
disappears or changes identity, they return
`ErrRootChanged`. Reauthorize and reopen; a symlink used to select the original
root was resolved at open and is not monitored. Purge before reopening to
discard an old policy's cache. An open handle doesn't reload another writer's
snapshot automatically; it still reconciles on each search.

The cache defaults to `trilark` under `os.UserCacheDir()`. Keep its base
trusted and outside all indexed roots. A SHA-256 of the canonical path,
opened directory's device and inode, ordered exclusion list, presence of an
`Allow` callback and policy key selects an owner-only directory (0700).
A move, replacement with a different inode or change from the older path-only
key starts a cold cache. `Purge` targets only the handle's own cache, not
abandoned directories. Account for those when expiring inactive caches.
`tree.idx` (0600) contains paths, metadata, classifications and bucket IDs, not source
bodies or queries. These signatures can still reveal information. Treat the
cache as sensitive. No encryption or secure erasure is provided.

Refresh reuses unchanged signatures, reconstructs postings and rewrites the
snapshot on changes. The data file is versioned and checksummed. The writer
locks the cache directory, syncs a temporary file, then renames it into place.
A failed traversal leaves the previous snapshot intact. Readers ignore an
abandoned temporary file, and the next write or purge removes it. A missing
or damaged snapshot falls back to scanning. This is a rebuildable cache,
not a durable database. Use one writer per root and policy.

A generation stores at most 4,194,304 postings and 16,384 distinct buckets
per file. Files beyond those or the build read budget stay `Unindexed` and
are always candidates. Each snapshot is limited to 32 MiB on disk plus one
pending replacement. Readers can retain older generations in memory. Builds
are serialized per handle; a watch waits after each pass instead of queuing
work. Limit the number of active trees and concurrent requests in the caller.

## Watch cost

A pass visits every eligible directory even on an idle tree.
It lists and sorts each directory, reads applicable ignore files and compares
metadata. Unchanged source bodies are not read and no snapshot is rewritten on
an unchanged pass without invalidations. Changed passes recompute signatures
only where needed but reconstruct the inverted lists and serialize the entire
snapshot. No work queues up while a pass or its callback is running.

Use `BenchmarkIdleRefresh` to estimate the cost per pass on the target machine.
With delay D and elapsed pass time T, one idle watcher runs about once per
D + T, not once per file event. Elapsed time is not CPU time. Longer delays
reduce idle I/O without delaying live query reconciliation. Stagger multiple
roots or schedule `Refresh` calls yourself with a concurrency limit. Cancel
watching when inactive. The library does not age out caches or pool handles.

## Local checks

`make check` checks formatting, runs vet and tests both packages. `make race`
runs race tests on a supported host. `make arm64` cross-builds the static
Linux/arm64 CLI. `make install BINDIR=...` overrides the default installation
directory; `PREFIX` and `DESTDIR` are also supported.

`make bench` generates 1,500 small files in 30 directories. Full builds
regenerate signatures without reuse, not with a flushed OS cache. Warm searches
reuse an open handle and a high limit so broad searches finish. Refresh changes
one file outside the timed interval. `BenchmarkFilterCandidates` excludes
enumeration and verification. Compare `selective` (shared handle) with
`reopen_selective` (load the warm snapshot, filter, close) on the same list.
Metrics include allocations, candidate and read
counts, and snapshot size. These synthetic measurements don't predict
performance on a particular repository or filesystem.
