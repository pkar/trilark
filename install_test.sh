#!/bin/sh
# Exercise the download path without GitHub credentials or network access.
set -eu
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
trap 'exit 1' HUP INT TERM
export HOME="$tmp/home" PATH="$tmp:$PATH" TRILARK_INSTALL_DIR="$tmp/bin dir"
export fixture="$tmp/release"
mkdir "$fixture" "$TRILARK_INSTALL_DIR"
PATH="$TRILARK_INSTALL_DIR:$PATH"
cat > "$tmp/gh" <<'SH'
#!/bin/sh
set -eu
case "$2" in
    view)
        test "$*" = 'release view -R github.com/pkar/trilark --json tagName --jq .tagName'
        echo view >> "$fixture/log"
        echo v1.2.3 ;;
    download)
        test "$*" = "release download v1.2.3 -R github.com/pkar/trilark -D $7 -p $asset -p checksums.txt"
        echo download >> "$fixture/log"
        cp "$fixture/$asset" "$fixture/checksums.txt" "$7/" ;;
    *) exit 1 ;;
esac
SH
cat > "$tmp/uname" <<'SH'
#!/bin/sh
case "$1" in -s) echo "$os" ;; -m) echo "$arch" ;; *) exit 1 ;; esac
SH
chmod +x "$tmp/gh" "$tmp/uname"
export os arch asset
bin=$TRILARK_INSTALL_DIR/trilark
for platform in Darwin:arm64:darwin-arm64 Linux:aarch64:linux-arm64 Linux:x86_64:linux-amd64; do
    os=${platform%%:*}
    rest=${platform#*:}
    arch=${rest%%:*}
    asset=trilark-${rest#*:}
    echo "$asset" > "$fixture/$asset"
    if command -v sha256sum >/dev/null; then
        (cd "$fixture" && sha256sum "$asset" > checksums.txt)
    else
        (cd "$fixture" && shasum -a 256 "$asset" > checksums.txt)
    fi
    : > "$fixture/log"
    sh install.sh >/dev/null
    test "$(cat "$fixture/log")" = "$(printf 'view\ndownload')"
    test -x "$bin"
    cmp "$fixture/$asset" "$bin"
done
: > "$fixture/log"
sh install.sh v1.2.3 >/dev/null
test "$(cat "$fixture/log")" = download
sh install.sh --from "$fixture" >/dev/null

# Failure must leave the previous installation untouched.
echo previous > "$bin"
reject() {
    if sh install.sh "$@" > "$tmp/out" 2>&1; then
        echo "unexpected success: $*" >&2
        exit 1
    fi
    test "$(cat "$bin")" = previous
    test -x "$bin"
}
: > "$fixture/log"
reject 'v1.2.3/invalid'
(arch=unsupported; reject)
test ! -s "$fixture/log"
manifest=$(cat "$fixture/checksums.txt")
printf '%s\n' "$manifest" "$manifest" > "$fixture/checksums.txt"
reject
printf '%s extra\n' "$manifest" > "$fixture/checksums.txt"
reject
: > "$fixture/checksums.txt"
reject
printf '%s\n' "$manifest" > "$fixture/checksums.txt"
echo corrupted > "$fixture/$asset"
reject
grep -q 'checksum mismatch' "$tmp/out"
