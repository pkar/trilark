# Trilark

Trilark is a pure-Go library and CLI for line-oriented code search in a live
working tree. It uses a private trigram index to skip unlikely files and checks
matches against current bytes. It needs no server, external commands or cgo.

From this checkout on macOS or Linux, with Go 1.27.5 or later:

```sh
make check
make install                  # defaults to ~/.local/bin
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
| [Using Trilark](docs/usage.md) | Commands, flags, Go API, coverage and limits |
| [Index design](docs/design.md) | File policy, freshness, storage, tradeoffs and benchmarks |

## Security

Report vulnerabilities privately. See [SECURITY.md](SECURITY.md).

## License

[MIT](LICENSE), Copyright (c) 2026 pkar. See [NOTICE](NOTICE).
