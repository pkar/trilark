#!/bin/sh
# Install a private GitHub release, or use a local directory from make dist.
set -eu
repo=github.com/pkar/trilark
fail() { echo "trilark install: $*" >&2; exit 1; }
case "$(uname -s)/$(uname -m)" in
    Darwin/arm64) asset=trilark-darwin-arm64 ;;
    Linux/x86_64|Linux/amd64) asset=trilark-linux-amd64 ;;
    Linux/aarch64|Linux/arm64) asset=trilark-linux-arm64 ;;
    *) fail 'unsupported platform; build from source with make install' ;;
esac

bindir=${TRILARK_INSTALL_DIR:-"$HOME/.local/bin"}
mkdir -p "$bindir"
[ ! -d "$bindir/trilark" ] || fail "$bindir/trilark is a directory"
# Stage on the destination filesystem so replacement is a single rename.
tmp=$(mktemp -d "$bindir/.trilark.XXXXXXXX")
trap 'rm -rf "$tmp"' EXIT
trap 'exit 1' HUP INT TERM

if [ "$#" -eq 2 ] && [ "$1" = --from ]; then
    cp "$2/$asset" "$2/checksums.txt" "$tmp/"
else
    [ "$#" -le 1 ] || fail 'usage: install.sh [vX.Y.Z | --from DIR]'
    command -v gh >/dev/null || fail 'install GitHub CLI and sign in with gh auth login'
    tag=${1-}
    if [ "$#" -eq 0 ]; then
        tag=$(gh release view -R "$repo" --json tagName --jq .tagName)
    fi
    case "$tag" in *[!v0-9.]*) fail 'invalid release tag' ;; esac
    printf '%s\n' "$tag" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+$' || fail 'expected vX.Y.Z'
    gh release download "$tag" -R "$repo" -D "$tmp" -p "$asset" -p checksums.txt
fi

expected=$(awk -v asset="$asset" '
    $2 == asset { count++; if (NF != 2) exit 1; digest = $1 }
    END { if (count != 1 || length(digest) != 64 || digest ~ /[^0-9a-f]/) exit 1; print digest }
' "$tmp/checksums.txt") || fail "missing, duplicate or invalid checksum for $asset"
if command -v sha256sum >/dev/null; then
    actual=$(sha256sum < "$tmp/$asset")
elif command -v shasum >/dev/null; then
    actual=$(shasum -a 256 < "$tmp/$asset")
else
    fail 'need sha256sum or shasum'
fi
[ "${actual%% *}" = "$expected" ] || fail "checksum mismatch for $asset"
chmod 0755 "$tmp/$asset"
mv -f "$tmp/$asset" "$bindir/trilark"
echo "installed $bindir/trilark"
case ":$PATH:" in *:"$bindir":*) ;; *) echo "note: $bindir is not on your PATH" >&2 ;; esac
