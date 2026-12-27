# Trilark

Trilark is a pure-Go library and CLI for line-oriented code search in a live
working tree. It uses a private trigram index to skip unlikely files and checks
matches against current bytes. It needs no server, external commands or cgo.

Install the latest [release](https://github.com/pkar/trilark/releases/latest)
on Apple silicon or Linux (amd64 or arm64). Sign in to GitHub CLI with read
access to the repository, then download and inspect the installer:

```sh
gh release download -R github.com/pkar/trilark -p install.sh
cat install.sh
sh install.sh
```

Or run `make check && make install` from a checkout with Go 1.27.5 or later.
Both install to `~/.local/bin` by default. Add it to `PATH`, then try:

```sh
trilark --version
cd /path/to/tree
trilark index .
trilark search 'HandleRequest'
trilark search -json -re -include '*.go' -C 1 'func (Handle|Serve)'
trilark watch .               # foreground; search from another terminal
```

Search works before the first build. Each query walks metadata, including new
untracked files. Watch updates the shared cache, not a search service. An exit
code of 1 means a complete miss; 2 means an error or incomplete search, even
if some matches were printed. Use `-json` for the generation, coverage and costs.

Embedding with your own reader? `Index.FilterCandidates` narrows a live list
of authorized paths for multiple patterns without reading file bodies. See
[candidate coverage](docs/usage.md#candidate-coverage) before pruning files
and [multiple roots](docs/usage.md#multiple-roots) for sharing an index.

| Guide | Contents |
| --- | --- |
| [Installation and releases](docs/install.md) | Checksums, version selection, offline installation and packaging |
| [Using Trilark](docs/usage.md) | Commands, flags, Go API, coverage and limits |
| [Index design](docs/design.md) | File policy, freshness, storage, tradeoffs and benchmarks |

## Security

Report vulnerabilities privately. See [SECURITY.md](SECURITY.md).

## License

[MIT](LICENSE), Copyright (c) 2026 pkar. See [NOTICE](NOTICE).
