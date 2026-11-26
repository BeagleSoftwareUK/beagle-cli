#!/bin/sh
# Installs beagle, the Beagle CRM command line, on macOS or Linux.
#
#   curl -fsSL https://beaglecrm.uk/install-cli | sh
#
# It downloads the newest published build for this machine, checks it against
# the release's SHA-256 checksum, and puts `beagle` in ~/.local/bin. It never
# asks for sudo.
#
#   BEAGLE_INSTALL_DIR   where to put it (default ~/.local/bin)
#   BEAGLE_VERSION       a version to install instead of the newest, e.g. v1.2.3
set -eu

# Everything runs from main, called on the last line, so a download cut short
# part way through this file runs nothing.
main() {
	repo="BeagleSoftwareUK/beagle-cli"
	if [ -n "${BEAGLE_VERSION:-}" ]; then
		base="https://github.com/$repo/releases/download/$BEAGLE_VERSION"
	else
		base="https://github.com/$repo/releases/latest/download"
	fi
	# For testing against a local copy of a release.
	proto="=https"
	if [ -n "${BEAGLE_RELEASE_URL:-}" ]; then
		base="$BEAGLE_RELEASE_URL"
		proto="=https,http"
	fi
	dir="${BEAGLE_INSTALL_DIR:-$HOME/.local/bin}"

	case "$(uname -s)" in
	Darwin) os=darwin ;;
	Linux) os=linux ;;
	*) fail "this script installs on macOS and Linux; on Windows see https://github.com/$repo#install" ;;
	esac
	case "$(uname -m)" in
	x86_64 | amd64) arch=amd64 ;;
	arm64 | aarch64) arch=arm64 ;;
	*) fail "there is no build for $(uname -m)" ;;
	esac
	archive="beagle_${os}_${arch}.tar.gz"

	tmp="$(mktemp -d)"
	trap 'rm -rf "$tmp"' EXIT INT TERM

	say "Downloading $archive"
	fetch "$base/$archive" "$tmp/$archive"
	fetch "$base/checksums.txt" "$tmp/checksums.txt"

	want="$(awk -v name="$archive" '$2 == name || $2 == "*" name { print $1 }' "$tmp/checksums.txt")"
	[ -n "$want" ] || fail "the release publishes no checksum for $archive"
	got="$(sha256 "$tmp/$archive")"
	[ "$got" = "$want" ] || fail "the download does not match its published checksum; nothing was installed"

	tar -xzf "$tmp/$archive" -C "$tmp" beagle
	mkdir -p "$dir"
	# Written beside the destination and renamed, so a running beagle is
	# replaced in one step and never left half written.
	cp "$tmp/beagle" "$dir/.beagle-new"
	chmod 755 "$dir/.beagle-new"
	mv -f "$dir/.beagle-new" "$dir/beagle"

	say "Installed $("$dir/beagle" --version) in $dir"
	case ":$PATH:" in
	*":$dir:"*) say "Run: beagle login" ;;
	*)
		say ""
		say "$dir is not on your PATH. Add this line to your shell's start-up file"
		say "(~/.zshrc for zsh, ~/.bashrc for bash), then open a new terminal:"
		say ""
		say "  export PATH=\"$dir:\$PATH\""
		say ""
		say "Then run: beagle login"
		;;
	esac
}

say() { printf '%s\n' "$*"; }

fail() {
	printf 'install: %s\n' "$*" >&2
	exit 1
}

fetch() {
	if command -v curl >/dev/null 2>&1; then
		curl -fsSL --proto "$proto" -o "$2" "$1" || fail "could not download $1"
	elif command -v wget >/dev/null 2>&1; then
		wget -q -O "$2" "$1" || fail "could not download $1"
	else
		fail "curl or wget is needed"
	fi
}

sha256() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | awk '{ print $1 }'
	elif command -v shasum >/dev/null 2>&1; then
		shasum -a 256 "$1" | awk '{ print $1 }'
	else
		fail "sha256sum or shasum is needed to check the download"
	fi
}

main "$@"
