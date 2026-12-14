#!/bin/sh
# Print the "Download" section of a release's notes, in markdown: one row per
# release archive with its platform, file name and SHA-256, read from the
# checksums file that scripts/dist.sh writes.
#
#   scripts/download-table.sh <version> dist/ringmaster-<version>-checksums.txt
set -eu

version="${1:?usage: scripts/download-table.sh <version> <checksums.txt>}"
sums="${2:?usage: scripts/download-table.sh <version> <checksums.txt>}"
[ -f "$sums" ] || { echo "no such file: $sums" >&2; exit 1; }

label() {
	case "$1" in
	darwin-arm64) echo "macOS, Apple silicon (arm64)" ;;
	darwin-amd64) echo "macOS, Intel (x64)" ;;
	windows-amd64) echo "Windows x64 (experimental)" ;;
	windows-arm64) echo "Windows arm64 (experimental)" ;;
	linux-amd64) echo "Linux x64" ;;
	linux-arm64) echo "Linux arm64" ;;
	*) echo "$1" ;;
	esac
}

# The order the table lists platforms in
order="darwin-arm64 darwin-amd64 windows-amd64 windows-arm64 linux-amd64 linux-arm64"

echo "## Download"
echo
echo "| Platform | File | sha256 |"
echo "|---|---|---|"
listed=""
for platform in $order; do
	for ext in tar.gz zip; do
		name="ringmaster-$version-$platform.$ext"
		hash="$(awk -v n="$name" '$2 == n || $2 == "*" n { print $1 }' "$sums")"
		[ -n "$hash" ] || continue
		echo "| $(label "$platform") | \`$name\` | \`$hash\` |"
		listed="$listed $name"
	done
done
# Anything the order above does not know, so a new platform is never left out
awk '{ sub(/^\*/, "", $2); print $1, $2 }' "$sums" | while read -r hash name; do
	case " $listed " in *" $name "*) continue ;; esac
	platform="${name#ringmaster-"$version"-}"
	platform="${platform%.tar.gz}"
	platform="${platform%.zip}"
	echo "| $(label "$platform") | \`$name\` | \`$hash\` |"
done
echo
echo "Install with \`curl -fsSL https://raw.githubusercontent.com/rigels-dev/ringmaster/main/install.sh | sh\` on Linux and macOS (or \`brew install rigels-dev/tap/ringmaster\`), and with \`irm https://raw.githubusercontent.com/rigels-dev/ringmaster/main/install.ps1 | iex\` in PowerShell on Windows."
