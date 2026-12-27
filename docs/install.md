# Installation and releases

## Install a binary

The [release assets](https://github.com/pkar/trilark/releases) include
`install.sh`, `checksums.txt`, `LICENSE`, `NOTICE` and three binaries:
`trilark-darwin-arm64`, `trilark-linux-arm64` and `trilark-linux-amd64`.
The binaries don't require Go. The installer uses a POSIX shell, `awk` and
`sha256sum` or `shasum`. For a download without a GitHub account, follow the
[README](../README.md) and use `--from`.

If you're signed in to GitHub CLI, `sh install.sh` resolves the latest release
once and downloads the matching binary and manifest. To pin both the installer
and the binary to a specific tag, run in an empty directory:

```sh
tag=v0.1.0
gh release download "$tag" -R github.com/pkar/trilark -p install.sh
cat install.sh
TRILARK_INSTALL_DIR="$HOME/.local/bin" sh install.sh "$tag"
"$HOME/.local/bin/trilark" --version
```

The installer checks exactly one SHA-256 entry for the selected binary from
the same release and replaces the executable only after verification. This
catches damaged downloads, not a compromised release or installer. Inspect the
script before running it. To install offline, copy the script, matching binary
and manifest from one trusted release and run `sh install.sh --from .` in that
directory. This mode needs neither GitHub CLI nor network access.

Set `TRILARK_INSTALL_DIR` to change the destination. Use a directory you own
and add it to `PATH`. Remove just the `trilark` binary to uninstall. This
doesn't remove indexes; use `trilark purge` first if needed.

## Build from source

With Go 1.27.5 or later and Make, run `make check` and `make install`.
`BINDIR` defaults to `$(PREFIX)/bin` with `PREFIX=$HOME/.local`. `DESTDIR`
stages a package. Use `make uninstall` with the same settings to remove it.
`make build` writes `./trilark`. Override `GO`, `VERSION` or `LDFLAGS` as
needed. A plain `go build ./cmd/trilark` reports `dev` for `--version`.

## Cut a release

Start from a clean, reviewed commit on `main`. Run `make check`, `make race`
and `CGO_ENABLED=0 go test ./...`. Choose an unused `vMAJOR.MINOR.PATCH` tag.
`make dist VERSION="$tag"` builds the release files in `build/dist` without
publishing. Test `sh install.sh --from build/dist` with `TRILARK_INSTALL_DIR`
set to a temporary directory and check the installed `trilark --version`.

Push the reviewed commit to `main`, then push its tag. The release workflow
runs the same Linux and macOS tests as CI, builds the three cgo-free binaries,
checks the manifest and tests the installer before creating a GitHub release.
Verify the tag, assets and a fresh install. Don't reuse an existing tag.
