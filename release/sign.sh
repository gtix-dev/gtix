#!/bin/sh
# Signs a published gtix release after rebuilding it: the release's binaries must be the ones
# this machine builds from the tag, so a release forged on GitHub (a changed workflow, a
# stolen account) is refused instead of signed.
#
#   release/sign.sh v1.2.3 [key]        (make sign-release V=v1.2.3 [KEY=...])
#   CHECK_ONLY=1 release/sign.sh v1.2.3 (make check-release V=v1.2.3): steps 1-3 only
#
# 1. the tag on GitHub (github.com/gtix-dev/gtix) must name the same commit as the tag here;
# 2. this repository's tag is cloned and built for every archive of the release, with the Go
#    version of its go.mod, the release's flags (.goreleaser.yaml) and none of this machine's
#    Go environment: the builds are reproducible, so each binary must match byte for byte, and
#    every other file of an archive must be the tag's own;
# 3. the release must hold exactly the archives checksums.txt lists, each matching it, and
#    checksums.txt nothing else; archives may hold regular files only;
# 4. checksums.txt is signed with the release key (ssh-keygen -Y sign, namespace gtix-release),
#    the signature checked against release/allowed_signers and uploaded as checksums.txt.sig.
#
# gtix update installs a downloaded release only when that signature verifies against the key
# built into gtix. The key (default ~/.ssh/id_ed25519_gtix_release) never leaves this machine.
set -eu
version=${1:?usage: release/sign.sh v1.2.3 [key]}
key=${2:-$HOME/.ssh/id_ed25519_gtix_release}
case $key in /*) ;; *) key=$(pwd)/$key ;; esac
repo=gtix-dev/gtix
top=$(cd "$(dirname "$0")/.." && pwd)
signers=$top/release/allowed_signers
sha256() { if command -v sha256sum >/dev/null; then sha256sum "$1"; else shasum -a 256 "$1"; fi | cut -d' ' -f1; }

url=https://github.com/$repo.git
local_tag=$(git -C "$top" rev-parse "$version^{commit}")
remote_tag=$(git ls-remote "$url" "refs/tags/$version^{}" | cut -f1)
[ -n "$remote_tag" ] || remote_tag=$(git ls-remote "$url" "refs/tags/$version" | cut -f1)
if [ "$local_tag" != "$remote_tag" ]; then
	echo "$version is $local_tag here but ${remote_tag:-missing} on $url: not signed" >&2
	exit 1
fi

dir=$(mktemp -d)
trap 'rm -rf "$dir"' EXIT
git clone -q --branch "$version" "$top" "$dir/src" 2>/dev/null
# the Go version CI builds with (actions/setup-go, go-version-file: go.mod): the toolchain
# line, else the go line
modjson=$(cd "$dir/src" && GOTOOLCHAIN=local go mod edit -json)
go=$(printf '%s\n' "$modjson" | sed -n 's/^[[:space:]]*"Toolchain": "\(go[0-9][^"]*\)".*/\1/p')
[ -n "$go" ] || go=go$(printf '%s\n' "$modjson" | sed -n 's/^[[:space:]]*"Go": "\([0-9][^"]*\)".*/\1/p')
case $go in go[0-9]*) ;; *) echo "no Go version in $version's go.mod: not signed" >&2; exit 1 ;; esac
# only these settings, as on CI: nothing from this machine's Go environment
build() {
	(cd "$dir/src" && env GOENV=off GOFLAGS= GOEXPERIMENT= GOFIPS140=off GOWORK=off GOAMD64=v1 GOARM64=v8.0 \
		GOTOOLCHAIN="$go" CGO_ENABLED=0 GOOS="$1" GOARCH="$2" \
		go build -buildvcs=true -trimpath -ldflags "-s -w -X main.version=$version" -o "$3" ./gtix)
}

cd "$dir"
refuse() { echo "$version: $*: not signed" >&2; exit 1; }
nl='
'
gh release download "$version" -R "$repo" -p checksums.txt -p 'gtix_*.tar.gz'
# checksums.txt: only lines "<sha256>  gtix_<version>_<os>_<arch>.tar.gz", each ended by a
# newline (a last line without one would be signed but not read here)
[ -s checksums.txt ] && [ "$(tail -c 1 checksums.txt | od -An -c | tr -d ' ')" = '\n' ] ||
	refuse "checksums.txt is empty or its last line has no newline"
line="^[0-9a-f]\{64\}  gtix_${version#v}_[a-z0-9]*_[a-z0-9]*\.tar\.gz\$"
! grep -v "$line" checksums.txt >/dev/null || refuse "checksums.txt has other lines: $(grep -v "$line" checksums.txt | head -1)"
# the release holds exactly these archives, checksums.txt and (when signed before) its .sig
gh release view "$version" -R "$repo" --json assets -q '.assets[].name' | grep -v '^checksums\.txt\(\.sig\)\{0,1\}$' | sort > assets
cut -c 67- checksums.txt | sort > listed
cmp -s assets listed || refuse "its archives are not the ones checksums.txt lists: $(diff assets listed | tr '\n' ' ')"
n=0
while read -r sum name; do
	[ "$(sha256 "$name")" = "$sum" ] || refuse "$name does not match checksums.txt"
	target=${name%.tar.gz}
	arch=${target##*_}
	os=${target%_*}
	os=${os##*_}
	mkdir "x-$os-$arch"
	tar xzf "$name" -C "x-$os-$arch"
	# regular files only: a link could stand for a file it is compared with
	[ -z "$(find "x-$os-$arch" ! -type f ! -type d)" ] || refuse "$name holds something other than files"
	[ -f "x-$os-$arch/gtix" ] || refuse "$name has no gtix"
	[ -z "$(find "x-$os-$arch" -name "*$nl*")" ] || refuse "$name has a file name with a newline"
	build "$os" "$arch" "$dir/gtix-$os-$arch"
	cmp -s "gtix-$os-$arch" "x-$os-$arch/gtix" || refuse "$name: its gtix is not the one built from the tag"
	(cd "x-$os-$arch" && find . -type f ! -path ./gtix) > files
	while read -r f; do
		cmp -s "x-$os-$arch/$f" "src/$f" || refuse "$name: $f is not the tag's"
	done < files
	n=$((n + 1))
done < checksums.txt
[ "$n" -gt 0 ] || refuse "checksums.txt lists no archive"
if [ -n "${CHECK_ONLY:-}" ]; then
	echo "$version: $n archives rebuilt and matched (not signed: CHECK_ONLY)"
	exit 0
fi

ssh-keygen -Y sign -q -f "$key" -n gtix-release checksums.txt
ssh-keygen -Y verify -q -f "$signers" -I gtix-release -n gtix-release -s checksums.txt.sig < checksums.txt
gh release upload "$version" -R "$repo" checksums.txt.sig --clobber
echo "$version: $n archives rebuilt and matched, checksums.txt signed: https://github.com/$repo/releases/tag/$version"
