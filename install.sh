#!/bin/sh
# Install deck (https://github.com/n-orlov/deck) from its latest GitHub release.
#
#   curl -fsSL https://raw.githubusercontent.com/n-orlov/deck/main/install.sh | sh
#
# Env:  DECK_VERSION=vX.Y.Z   pin a release (default: latest)
#       DECK_INSTALL_DIR=DIR  where to put the binary (default: ~/.local/bin)
#       DECK_REQUIRE_IMMUTABLE=0  install a release GitHub does not report as
#                             immutable (default: refuse it). Only the exact
#                             value 0 opts out; the checksum is then the only check.
#
# Integrity: the asset is checked against checksums.txt, which is downloaded
# from the SAME release as the asset. That catches a corrupt or truncated
# download, not tampering: whoever can replace the asset can replace
# checksums.txt as well. All downloads are HTTPS-only (--proto =https).
#
# Immutability: before downloading anything the script asks the GitHub release
# API (api.github.com/repos/$REPO/releases/tags/<tag>, over HTTPS with curl)
# whether the release is an immutable release, whose assets cannot be replaced
# after publication, and refuses one that does not report "immutable": true, or
# whose answer cannot be read, with nothing installed. `latest` is first
# resolved to a tag, and that tag is what is checked and downloaded.
#
# Uses an authenticated `gh` when present, otherwise plain curl. Linux and macOS only; on Windows run it inside WSL.
set -eu

REPO=n-orlov/deck
version="${DECK_VERSION:-latest}"
dir="${DECK_INSTALL_DIR:-$HOME/.local/bin}"

os=$(uname -s | tr '[:upper:]' '[:lower:]')
arch=$(uname -m)
case "$os" in
  linux | darwin) ;;
  *) echo "deck: unsupported OS '$os' -- deck needs tmux; on Windows use WSL" >&2; exit 1 ;;
esac
case "$arch" in
  x86_64 | amd64) arch=amd64 ;;
  aarch64 | arm64) arch=arm64 ;;
  *) echo "deck: unsupported architecture '$arch'" >&2; exit 1 ;;
esac
asset="deck_${os}_${arch}.tar.gz"

api="https://api.github.com/repos/$REPO/releases"

apiget() { # apiget <path under releases/>: print the JSON answer
  curl --proto =https --tlsv1.2 -fsSL -H 'Accept: application/vnd.github+json' "$api/$1"
}

# member NAME VALUE-BRE: print the first "NAME": value in $body, captured by
# VALUE-BRE's \(...\) group. POSIX BRE only (no \| alternation), so BSD sed on
# macOS reads it the same as GNU sed. Splitting on commas puts each member of
# a one-line (minified) answer on its own line, as a pretty-printed one already is.
member() {
  printf '%s\n' "$body" | tr ',' '\n' | sed -n "s/^.*\"$1\"[[:space:]]*:[[:space:]]*$2.*\$/\\1/p" | head -n 1
}

# Pin latest to a tag, so the release checked is the release downloaded.
check_immutable() {
  if [ "${DECK_REQUIRE_IMMUTABLE:-}" = 0 ]; then
    echo "deck: warning -- DECK_REQUIRE_IMMUTABLE=0: not checking that $version is an immutable release; only its checksum is verified" >&2
    return 0
  fi
  if [ "$version" = latest ]; then
    body=$(apiget latest) || body=
    version=$(member tag_name '"\([^"]*\)"')
    if [ -z "$version" ]; then
      echo "deck: could not resolve the latest release from the GitHub API (offline or rate-limited?); nothing was installed (DECK_VERSION=vX.Y.Z pins one)" >&2
      exit 1
    fi
  fi
  case "$version" in
    '' | *[!A-Za-z0-9._-]*) echo "deck: '$version' is not a release tag; nothing was installed" >&2; exit 1 ;;
  esac
  body=$(apiget "tags/$version") || body=
  state=$(member immutable '\([a-z]*\)')
  if [ "$state" != true ]; then
    echo "deck: release $version was not confirmed to be an immutable release by the GitHub API (it reported '${state:-no usable answer}'); nothing was installed" >&2
    echo "deck: set DECK_REQUIRE_IMMUTABLE=0 to install it anyway, on its checksum alone" >&2
    exit 1
  fi
}
check_immutable

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT INT TERM

fetch() { # fetch <asset> into $tmp
  if command -v gh >/dev/null 2>&1 && gh auth status >/dev/null 2>&1; then
    if [ "$version" = latest ]; then
      gh release download -R "$REPO" -p "$1" -D "$tmp" --clobber
    else
      gh release download "$version" -R "$REPO" -p "$1" -D "$tmp" --clobber
    fi
  else
    if [ "$version" = latest ]; then
      url="https://github.com/$REPO/releases/latest/download/$1"
    else
      url="https://github.com/$REPO/releases/download/$version/$1"
    fi
    curl --proto =https --tlsv1.2 -fsSL -o "$tmp/$1" "$url"
  fi
}

echo "deck: fetching $version $asset"
fetch "$asset"
fetch checksums.txt

# Verify: sha256sum on Linux, shasum on macOS.
if command -v sha256sum >/dev/null 2>&1; then
  (cd "$tmp" && grep " $asset\$" checksums.txt | sha256sum -c --quiet -)
else
  (cd "$tmp" && grep " $asset\$" checksums.txt | shasum -a 256 -c --quiet -)
fi

tar -xzf "$tmp/$asset" -C "$tmp"
mkdir -p "$dir"
# Copy then rename: replacing a running deck in place fails with "text file busy".
cp "$tmp/deck" "$dir/deck.new"
chmod 0755 "$dir/deck.new"
mv -f "$dir/deck.new" "$dir/deck"

echo "deck: installed $("$dir/deck" --version) -> $dir/deck"
case ":$PATH:" in
  *":$dir:"*) ;;
  *) echo "deck: note -- $dir is not on your PATH" >&2 ;;
esac
if ! command -v tmux >/dev/null 2>&1; then
  echo "deck: note -- tmux >= 3.2 is required and was not found on PATH" >&2
fi
