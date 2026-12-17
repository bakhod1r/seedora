#!/bin/sh
#
# Install Seedora from a GitHub release.
#
#   curl -fsSL https://raw.githubusercontent.com/bakhod1r/seedora/main/install.sh | sh
#
# What it does: works out the platform, downloads the matching archive and the
# release's checksums.txt, verifies one against the other, and puts the binary
# somewhere on PATH. What it does not do: run anything as root on its own. If the
# install directory needs privileges the script says so and stops, rather than
# reaching for sudo in a pipe from the internet.
#
# Environment:
#   SEEDORA_VERSION   a tag such as v0.8.0 (default: the latest release)
#   SEEDORA_TAGS      engine set — enterprise, warehouse, nosql, all
#                     (default: the standard build: PostgreSQL, MySQL, SQLite,
#                     SQL Server, ClickHouse)
#   SEEDORA_BIN_DIR   where to install (default: the first writable of
#                     ~/.local/bin, /usr/local/bin)

set -eu

REPO="bakhod1r/seedora"

say()  { printf '%s\n' "$*"; }
die()  { printf 'seedora: %s\n' "$*" >&2; exit 1; }

need() {
	command -v "$1" >/dev/null 2>&1 || die "this script needs $1 and cannot find it"
}

need uname
need mkdir
need tar

# One of these is enough; both are not always present.
if command -v curl >/dev/null 2>&1; then
	# Quiet on failure: the script's own message names the asset and what to do
	# about it, and curl's "error 404" printed first only obscures it.
	fetch() { curl -fsSL "$1" -o "$2" 2>/dev/null; }
	fetch_stdout() { curl -fsSL "$1"; }
elif command -v wget >/dev/null 2>&1; then
	fetch() { wget -qO "$2" "$1" 2>/dev/null; }
	fetch_stdout() { wget -qO- "$1"; }
else
	die "this script needs curl or wget and cannot find either"
fi

# ---------------------------------------------------------------- platform

os=$(uname -s)
case "$os" in
	Linux)  goos=linux ;;
	Darwin) goos=darwin ;;
	MINGW*|MSYS*|CYGWIN*)
		die "this script does not install on Windows — download the .zip from https://github.com/$REPO/releases" ;;
	*) die "unsupported operating system: $os" ;;
esac

arch=$(uname -m)
case "$arch" in
	x86_64|amd64) goarch=amd64 ;;
	arm64|aarch64) goarch=arm64 ;;
	*) die "unsupported architecture: $arch" ;;
esac

tags=${SEEDORA_TAGS:-}
# The tagged builds ship for linux/amd64 and darwin/arm64 only, which is what
# the release matrix builds. Saying so here beats a 404 from the download.
if [ -n "$tags" ]; then
	case "$goos/$goarch" in
		linux/amd64|darwin/arm64) ;;
		*) die "the $tags build is not published for $goos/$goarch — build it yourself with: go build -tags $tags ./cmd/seedora" ;;
	esac
	case "$tags" in
		enterprise|warehouse|nosql|all) ;;
		*) die "unknown engine set: $tags (enterprise, warehouse, nosql, all)" ;;
	esac
fi

# ----------------------------------------------------------------- version

version=${SEEDORA_VERSION:-}
if [ -z "$version" ]; then
	# The redirect on /releases/latest carries the tag, which avoids the API and
	# its rate limit for an unauthenticated caller.
	if command -v curl >/dev/null 2>&1; then
		version=$(curl -fsSLI -o /dev/null -w '%{url_effective}' "https://github.com/$REPO/releases/latest" | sed 's#.*/tag/##')
	else
		version=$(wget -qS --max-redirect 5 -O /dev/null "https://github.com/$REPO/releases/latest" 2>&1 |
			sed -n 's#.*/releases/tag/\(.*\)#\1#p' | tail -1 | tr -d '\r')
	fi
	[ -n "$version" ] || die "could not work out the latest version — set SEEDORA_VERSION to a tag"
fi

base="seedora_${version}_${goos}_${goarch}${tags:+_$tags}"
archive="${base}.tar.gz"
url="https://github.com/$REPO/releases/download/${version}/${archive}"
sums="https://github.com/$REPO/releases/download/${version}/checksums.txt"

# ---------------------------------------------------------------- download

tmp=$(mktemp -d)
# The trap covers every exit, including the failures below: a half-downloaded
# archive left in /tmp is the kind of thing that gets used by the next attempt.
trap 'rm -rf "$tmp"' EXIT INT TERM

say "Downloading $archive"
fetch "$url" "$tmp/$archive" || die "no such release asset: $url"

# Checksum, because this is a binary from the internet. A release with no
# checksums.txt is a release this script will not install.
say "Verifying the checksum"
fetch "$sums" "$tmp/checksums.txt" || die "the release has no checksums.txt — refusing to install unverified"

expected=$(grep " \{1,2\}${archive}\$" "$tmp/checksums.txt" | awk '{print $1}' | head -1)
[ -n "$expected" ] || die "checksums.txt does not mention $archive"

if command -v sha256sum >/dev/null 2>&1; then
	actual=$(sha256sum "$tmp/$archive" | awk '{print $1}')
elif command -v shasum >/dev/null 2>&1; then
	actual=$(shasum -a 256 "$tmp/$archive" | awk '{print $1}')
else
	die "this script needs sha256sum or shasum to verify the download"
fi

[ "$actual" = "$expected" ] || die "checksum mismatch for $archive
  expected $expected
  got      $actual
Do not use this file."

# ----------------------------------------------------------------- install

tar xzf "$tmp/$archive" -C "$tmp"
[ -f "$tmp/seedora" ] || die "the archive does not contain a seedora binary"

dir=${SEEDORA_BIN_DIR:-}
if [ -z "$dir" ]; then
	for candidate in "$HOME/.local/bin" /usr/local/bin; do
		if [ -d "$candidate" ] && [ -w "$candidate" ]; then
			dir=$candidate
			break
		fi
	done
fi
# ~/.local/bin is created rather than falling back to a directory that needs
# root: an install that silently needs privileges is worse than one that makes a
# directory.
if [ -z "$dir" ]; then
	dir="$HOME/.local/bin"
	mkdir -p "$dir"
fi
[ -w "$dir" ] || die "$dir is not writable — set SEEDORA_BIN_DIR to somewhere that is, or create it with the privileges you want to use"

install -m 0755 "$tmp/seedora" "$dir/seedora" 2>/dev/null ||
	{ cp "$tmp/seedora" "$dir/seedora" && chmod 0755 "$dir/seedora"; }

say "Installed seedora $version to $dir/seedora"
case ":$PATH:" in
	*":$dir:"*) ;;
	*) say "note: $dir is not on your PATH — add it, or run $dir/seedora" ;;
esac
say "Try: seedora --dsn ./dev.db"
