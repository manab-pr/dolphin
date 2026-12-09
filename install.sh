#!/bin/sh
# Installs the dolphin CLI from the project's GitHub releases.
#
#   curl -fsSL https://raw.githubusercontent.com/manab-pr/dolphin/main/install.sh | sh
#
# Settings, all optional:
#   DOLPHIN_VERSION       a release tag such as v0.3.0; default: the latest
#   DOLPHIN_INSTALL_DIR   where to put the binary; default: ~/.local/bin
#   DOLPHIN_DOWNLOAD_URL  where the release files are; overrides DOLPHIN_VERSION
#
# The archive is checked against the release's checksums.txt before
# anything is installed.
set -eu

repo="manab-pr/dolphin"

fail() {
	echo "install.sh: $*" >&2
	exit 1
}

case "$(uname -s)" in
Darwin) os=darwin ;;
Linux) os=linux ;;
*) fail "unsupported system $(uname -s); on Windows, download dolphin_windows_amd64.zip from https://github.com/$repo/releases" ;;
esac
case "$(uname -m)" in
x86_64 | amd64) arch=amd64 ;;
arm64 | aarch64) arch=arm64 ;;
*) fail "unsupported processor $(uname -m)" ;;
esac

if [ -n "${DOLPHIN_DOWNLOAD_URL:-}" ]; then
	base="$DOLPHIN_DOWNLOAD_URL"
	case "$base" in
	https://*) ;;
	*) fail "DOLPHIN_DOWNLOAD_URL must be an https:// address" ;;
	esac
elif [ -n "${DOLPHIN_VERSION:-}" ]; then
	base="https://github.com/$repo/releases/download/$DOLPHIN_VERSION"
else
	base="https://github.com/$repo/releases/latest/download"
fi
dir="${DOLPHIN_INSTALL_DIR:-$HOME/.local/bin}"
archive="dolphin_${os}_${arch}.tar.gz"

command -v curl >/dev/null 2>&1 || fail "curl is needed"
if command -v sha256sum >/dev/null 2>&1; then
	sha() { sha256sum "$1" | cut -d ' ' -f 1; }
elif command -v shasum >/dev/null 2>&1; then
	sha() { shasum -a 256 "$1" | cut -d ' ' -f 1; }
else
	fail "sha256sum or shasum is needed to check the download"
fi

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT INT TERM

# HTTPS only, redirects included, so nobody on the network can swap the
# download; the checksum then catches a damaged one.
download() {
	curl -fsSL --proto '=https' --proto-redir '=https' --tlsv1.2 "$1" -o "$2"
}

echo "Downloading $archive from $base"
download "$base/$archive" "$tmp/$archive" || fail "could not download $base/$archive"
download "$base/checksums.txt" "$tmp/checksums.txt" || fail "could not download $base/checksums.txt"

want="$(awk -v f="$archive" '$2 == f { print $1 }' "$tmp/checksums.txt")"
[ -n "$want" ] || fail "checksums.txt has no entry for $archive"
got="$(sha "$tmp/$archive")"
[ "$want" = "$got" ] || fail "checksum mismatch for $archive: expected $want, got $got"

tar -xzf "$tmp/$archive" -C "$tmp" dolphin
mkdir -p "$dir"
# Replace in one step, so a running dolphin is never half-written.
cp "$tmp/dolphin" "$dir/.dolphin.new"
chmod 755 "$dir/.dolphin.new"
mv -f "$dir/.dolphin.new" "$dir/dolphin"

echo "Installed $("$dir/dolphin" --version) to $dir/dolphin"
case ":$PATH:" in
*":$dir:"*) ;;
*) echo "Add $dir to your PATH, for example: echo 'export PATH=\"$dir:\$PATH\"' >> ~/.zshrc" ;;
esac
echo "Next, with a team hub:  dolphin login <hub-url>   then: dolphin connect"
echo "Or on your own:         dolphin init              then: dolphin connect"
echo "Docs: https://manab-pr.github.io/dolphin/"
