#!/bin/sh
# Installs afk from a GitHub release.
#
#   curl -fsSL https://raw.githubusercontent.com/homelab-0/agent-flow-kit/master/install.sh | sh
#
# It downloads the archive for this machine and the release's checksums
# file, and installs only when the archive's SHA-256 matches. When cosign
# is installed it also verifies that the checksums file was signed by this
# repository's release workflow, and stops if it wasn't.
#
# Settings, all optional:
#   AFK_VERSION      a version such as 0.5.0 (default: the newest release)
#   AFK_INSTALL_DIR  where afk goes (default: ~/.local/bin)
#   AFK_BASE_URL     a mirror of the repository's releases
#
# Linux and macOS, amd64 and arm64. On Windows use npm or a release zip.
#
# Exit status: 0 when afk is installed, 1 when nothing was installed, and
# 3 when afk is installed but the receipt for "afk update" couldn't be
# written.

set -eu

REPO="https://github.com/homelab-0/agent-flow-kit"
# The first release whose "afk update" can replace an afk this script
# installed. An older one is updated by running this script again.
UPDATE_SINCE_MAJOR=0
UPDATE_SINCE_MINOR=6
IDENTITY='^https://github.com/homelab-0/agent-flow-kit/\.github/workflows/release\.yml@refs/tags/'
ISSUER="https://token.actions.githubusercontent.com"

say() { printf '%s\n' "$*"; }
fail() {
	printf 'install.sh: %s\n' "$*" >&2
	exit 1
}

# fetch URL FILE downloads one file. Over https it refuses anything else,
# redirects included.
fetch() {
	case "$1" in
	https://*) curl -fsSL --proto '=https' --tlsv1.2 -o "$2" "$1" ;;
	*) curl -fsSL -o "$2" "$1" ;;
	esac
}

# sha256_of FILE prints the file's SHA-256, and fails when no tool gives
# one. The file goes in on stdin: given a name with a backslash in it,
# sha256sum and shasum print the hash with a backslash in front.
sha256_of() {
	if command -v sha256sum >/dev/null 2>&1; then
		hash=$(sha256sum <"$1" | awk '{print $1}')
	elif command -v shasum >/dev/null 2>&1; then
		hash=$(shasum -a 256 <"$1" | awk '{print $1}')
	elif command -v openssl >/dev/null 2>&1; then
		hash=$(openssl dgst -sha256 <"$1" | awk '{print $NF}')
	else
		return 1
	fi
	case "$hash" in
	*[!0-9a-f]* | "") return 1 ;;
	esac
	[ "${#hash}" -eq 64 ] || return 1
	printf '%s\n' "$hash"
}

# updates_itself VERSION says whether that release's "afk update" knows
# about this script's receipt.
updates_itself() {
	major="${1%%.*}"
	rest="${1#*.}"
	minor="${rest%%.*}"
	case "$major$minor" in
	*[!0-9]* | "") return 1 ;;
	esac
	[ "$major" -gt "$UPDATE_SINCE_MAJOR" ] ||
		{ [ "$major" -eq "$UPDATE_SINCE_MAJOR" ] && [ "$minor" -ge "$UPDATE_SINCE_MINOR" ]; }
}

main() {
	command -v curl >/dev/null 2>&1 || fail "curl is needed to download afk"
	command -v tar >/dev/null 2>&1 || fail "tar is needed to unpack afk"
	[ -n "${HOME:-}" ] || fail "HOME is not set"

	case "$(uname -s)" in
	Linux) os=linux ;;
	Darwin) os=darwin ;;
	*) fail "this script installs afk on Linux and macOS. On $(uname -s), use: npm install -g @homelab0/afk" ;;
	esac
	case "$(uname -m)" in
	x86_64 | amd64) arch=amd64 ;;
	aarch64 | arm64) arch=arm64 ;;
	*) fail "there is no afk release for $(uname -m)" ;;
	esac

	base="${AFK_BASE_URL:-$REPO}"
	base="${base%/}"
	version="${AFK_VERSION:-}"
	version="${version#v}"
	newest=no
	if [ -z "$version" ]; then
		newest=yes
		# releases/latest redirects to the newest release's tag.
		case "$base" in
		https://*) latest=$(curl -fsSLI --proto '=https' --tlsv1.2 -o /dev/null -w '%{url_effective}' "$base/releases/latest") ;;
		*) latest=$(curl -fsSLI -o /dev/null -w '%{url_effective}' "$base/releases/latest") ;;
		esac || fail "couldn't find the newest release at $base"
		version="${latest##*/tag/v}"
		[ "$version" != "$latest" ] || fail "couldn't read the newest release from $latest"
	fi
	case "$version" in
	*[!0-9A-Za-z.-]* | "") fail "\"$version\" is not a version" ;;
	esac

	dir="${AFK_INSTALL_DIR:-$HOME/.local/bin}"
	archive="afk_${version}_${os}_${arch}.tar.gz"
	sums="afk_${version}_checksums.txt"
	from="$base/releases/download/v$version"

	tmp=$(mktemp -d "${TMPDIR:-/tmp}/afk-install.XXXXXX") || fail "couldn't make a temporary folder"
	# new is the copy being written beside the target ("" when there is
	# none): whatever stops the script, it is not left behind.
	new=""
	trap 'rm -rf "$tmp"; [ -z "$new" ] || rm -f "$new"' EXIT
	trap 'rm -rf "$tmp"; [ -z "$new" ] || rm -f "$new"; exit 130' INT TERM HUP PIPE

	say "Downloading afk $version for $os/$arch"
	fetch "$from/$sums" "$tmp/$sums" || {
		# GitHub names a release as soon as it is tagged, and the release
		# workflow uploads its files some minutes later.
		[ "$newest" = no ] || fail "couldn't download $sums from $from. If afk $version was released in the last few minutes its files may not be up yet: try again shortly, or set AFK_VERSION to the release before it"
		fail "couldn't download $sums from $from"
	}
	fetch "$from/$archive" "$tmp/$archive" || {
		# The release's files go up one at a time.
		[ "$newest" = no ] || fail "couldn't download $archive from $from. If afk $version was released in the last few minutes its files may not all be up yet: try again shortly, or set AFK_VERSION to the release before it"
		fail "couldn't download $archive from $from"
	}

	want=$(awk -v name="$archive" '$2 == name || $2 == "*" name {print $1; exit}' "$tmp/$sums")
	[ -n "$want" ] || fail "$sums doesn't list $archive"
	got=$(sha256_of "$tmp/$archive") || fail "no sha256sum, shasum or openssl that gives a SHA-256 to check the download with, so nothing was installed"
	[ "$got" = "$want" ] || fail "$archive doesn't match its SHA-256 in $sums, so nothing was installed"
	say "Checked $archive against $sums (SHA-256)"

	if command -v cosign >/dev/null 2>&1; then
		fetch "$from/$sums.sigstore.json" "$tmp/$sums.sigstore.json" || fail "couldn't download the signature for $sums"
		cosign verify-blob --bundle "$tmp/$sums.sigstore.json" \
			--certificate-identity-regexp "$IDENTITY" \
			--certificate-oidc-issuer "$ISSUER" \
			"$tmp/$sums" >"$tmp/cosign.out" 2>&1 || {
			# What cosign said is shown: a signature that doesn't match and
			# a cosign that couldn't reach Sigstore need different fixes.
			sed 's/^/cosign: /' "$tmp/cosign.out" | head -n 20 >&2
			fail "cosign couldn't verify that $sums was signed by AFK's release workflow, so nothing was installed"
		}
		say "Verified the signature on $sums with cosign"
	else
		say "cosign isn't installed, so the signature on $sums wasn't checked"
	fi

	mkdir "$tmp/out" || fail "couldn't make a temporary folder"
	tar -xzf "$tmp/$archive" -C "$tmp/out" afk || fail "couldn't unpack $archive"
	# The afk in the archive is a file with something in it, not a link
	# to a file that is already on this machine.
	if [ -L "$tmp/out/afk" ] || [ ! -f "$tmp/out/afk" ] || [ ! -s "$tmp/out/afk" ]; then
		fail "$archive has no afk in it"
	fi
	chmod 755 "$tmp/out/afk"

	# The folder as it was asked for, to look for on PATH.
	asked="${dir%/}"
	[ -n "$asked" ] || asked=/
	# A relative folder starts with ./ so that no name (-, say) is taken
	# for an option or for the folder cd was in before.
	case "$dir" in
	/*) ;;
	*) dir="./$dir" ;;
	esac
	mkdir -p "$dir" || fail "couldn't create $asked"
	# The folder by its full path, so a relative AFK_INSTALL_DIR (and a
	# CDPATH that would send cd somewhere else) can't put one path in the
	# receipt and the binary in another.
	dir=$(CDPATH='' cd -- "$dir" && pwd -P) || fail "couldn't open $asked"
	[ ! -d "$dir/afk" ] || fail "$dir/afk is a folder, so afk can't be installed as $dir/afk. Set AFK_INSTALL_DIR to another folder"
	# Copy beside the target, then rename: an afk that is running keeps
	# working, and there is never half a file.
	new="$dir/.afk-new.$$"
	cp "$tmp/out/afk" "$new" || fail "couldn't write to $dir"
	mv -f "$new" "$dir/afk" || fail "couldn't write $dir/afk"
	new=""
	# afk is installed. From here on a reader that went away (a closed
	# pipe) doesn't turn that into a failure.
	trap '' PIPE

	# The receipt is how "afk update" knows this script installed it.
	state="${XDG_STATE_HOME:-}"
	case "$state" in
	/*) ;;
	*) state="$HOME/.local/state" ;;
	esac
	# It names the file and its SHA-256, so it stops claiming the path
	# once something else is put there.
	target="$dir/afk"
	receipt=yes
	sum=$(sha256_of "$target") || receipt=no
	[ -n "$sum" ] || receipt=no
	mkdir -p "$state/afk" 2>/dev/null || receipt=no
	if [ "$receipt" = yes ]; then
		{ printf 'install.sh\n%s\n%s\n' "$target" "$sum" >"$state/afk/install"; } 2>/dev/null || receipt=no
	fi

	say "Installed afk $version to $target" || :
	case ":${PATH:-}:" in
	*":$dir:"* | *":$asked:"* | *":$asked/:"*) ;;
	*) say "$dir isn't on your PATH. Add it, for example with: export PATH=\"$dir:\$PATH\"" || : ;;
	esac
	if [ "$receipt" = yes ]; then
		if ! updates_itself "$version"; then
			say "afk $version can't update an afk this script installed. To update it, run this script again." || :
		elif [ -n "${AFK_BASE_URL:-}" ]; then
			# afk update reads GitHub's releases, not a mirror.
			say "\"afk update\" downloads from GitHub, not from $base. To update from $base, run this script again." || :
		else
			say "Later, \"afk update\" moves it to the newest release." || :
		fi
	else
		printf 'install.sh: afk is installed, but the receipt could not be written to %s, so "afk update" will not replace this afk. Make that folder writable and run this script again. Until then, this script is how to update it.\n' "$state/afk/install" >&2
		exit 3
	fi
}

# The script does nothing until the last line, so a download that was cut
# short can't run half of it.
main "$@"
