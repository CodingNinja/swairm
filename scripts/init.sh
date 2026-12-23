#!/bin/sh
# Sets a machine up to build this repository: git, and a Go at least as new as go.mod asks for. swairm runs it
# when the project arrives on a machine (the init in swairm.json), and it is safe to run again. It installs what
# it can. What only a person can do it prints as its last lines, one "NEEDS YOU" line each, and exits 1.
cd "$(dirname "$0")/.." || exit 1

needs=""
ask() {
	needs="${needs}NEEDS YOU: $1
"
}
# atleast A B: version B is A or newer.
atleast() { [ "$(printf '%s\n%s\n' "$1" "$2" | sort -V | head -n 1)" = "$1" ]; }
goversion() { go env GOVERSION 2>/dev/null | sed 's/^go//'; }

command -v git >/dev/null 2>&1 || ask "install git (on macOS: xcode-select --install)"

want=$(awk '$1 == "go" { print $2; exit }' go.mod)
have=$(goversion)
if [ -z "$have" ] || ! atleast "$want" "$have"; then
	if command -v brew >/dev/null 2>&1; then
		echo "installing Go with Homebrew: this machine has ${have:-none}, go.mod asks for $want"
		if brew list go >/dev/null 2>&1; then brew upgrade go; else brew install go; fi
	fi
	hash -r 2>/dev/null
	have=$(goversion)
	if [ -z "$have" ] || ! atleast "$want" "$have"; then
		ask "install Go $want or newer (https://go.dev/dl/) and put it first on the PATH; found: ${have:-none}"
	fi
fi

if [ -n "$needs" ]; then
	printf '%s' "$needs"
	exit 1
fi
if ! go build ./...; then
	echo "NEEDS YOU: go build ./... fails on this machine with Go $have: the lines above say why"
	exit 1
fi
echo "READY git $(git --version | awk '{print $3}'), go $have"
