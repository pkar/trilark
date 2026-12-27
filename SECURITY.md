# Security

Report vulnerabilities privately to the repository owner. Include the
revision, operating system and steps to reproduce with synthetic files.
Don't post source files, queries or index snapshots in a public issue.

Treat the index as sensitive. It stores paths and signatures that can reveal
information about file contents. Keep the cache private and outside the trees
you search. See [file policy](docs/design.md#file-policy) for what Trilark
skips and why those checks aren't a sandbox.
