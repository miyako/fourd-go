#!/bin/sh
# Copies the C sources of an SQLlib_4D release into internal/clib, unchanged.
#
#   scripts/vendor-sqllib.sh v2.0.1    vendor this tag, or a full commit hash
#   scripts/vendor-sqllib.sh --check   fail if internal/clib differs from what
#                                      internal/clib/VENDOR names
#
# Module downloads contain no submodules and cgo compiles only what lies next to
# the Go files, hence the copy. SQLLIB_REPOSITORY overrides where it comes from.
set -eu
here=$(cd "$(dirname "$0")/.." && pwd)
target=$here/internal/clib
repository=${SQLLIB_REPOSITORY:-https://github.com/miyako/SQLlib_4D}
work=$(mktemp -d "${TMPDIR:-/tmp}/vendor-sqllib.XXXXXX")
trap 'rm -rf "${work:?}"' EXIT

sha256() {
	if command -v sha256sum >/dev/null 2>&1; then sha256sum "$@"; else shasum -a 256 "$@"; fi
}

# Fills $work/files with what internal/clib should hold for tag $1.
collect() {
	case $1 in
	v*) ref=refs/tags/$1 ;;
	*) ref=$1 ;;
	esac
	git init -q "$work/source"
	git -C "$work/source" fetch -q --depth 1 "$repository" "$ref"
	git -C "$work/source" -c advice.detachedHead=false -c core.autocrlf=false checkout -q FETCH_HEAD
	mkdir "$work/files"
	cp "$work"/source/lib4d_sql/*.c "$work"/source/lib4d_sql/*.h "$work/files/"
	cp "$work/source/lib4d_sql/LICENSE" "$work/source/lib4d_sql/CREDITS" "$work/files/"
	{
		echo "SQLlib_4D $1"
		echo "commit $(git -C "$work/source" rev-parse HEAD)"
		(cd "$work/files" && LC_ALL=C sha256 ./* | sed 's# [ *]\./#  #')
	} >"$work/VENDOR"
	mv "$work/VENDOR" "$work/files/VENDOR"
}

# The library's files in internal/clib: everything but our own.
vendored() {
	(cd "$target" && LC_ALL=C ls | grep -v -e '\.go$' -e '^shim\.[ch]$') || true
}

case ${1:-} in
--check)
	collect "$(sed -n 's/^SQLlib_4D //p' "$target/VENDOR")"
	vendored >"$work/have"
	(cd "$work/files" && LC_ALL=C ls) | diff "$work/have" - || {
		echo "internal/clib has other files than SQLlib_4D" >&2
		exit 1
	}
	while read -r file; do
		cmp "$target/$file" "$work/files/$file" || exit 1
	done <"$work/have"
	echo "internal/clib is $(head -n 1 "$target/VENDOR"), unchanged"
	;;
v* | [0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f][0-9a-f]*)
	collect "$1"
	vendored | while read -r file; do
		rm "${target:?}/${file:?}"
	done
	cp "$work"/files/* "$target/"
	head -n 2 "$target/VENDOR"
	;;
*)
	sed -n '2,6s/^# \{0,1\}//p' "$0" >&2
	exit 2
	;;
esac
