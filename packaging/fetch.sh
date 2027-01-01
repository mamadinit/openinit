#!/bin/bash
# Downloads a program that openinit bundles or tests against, checks it against
# the hash written here, and prints where it is.
# usage: fetch.sh mihomo|xray
set -euo pipefail
cache=$(cd "$(dirname "$0")/.." && pwd)/dist/cache
case $1 in
mihomo)
	version=v1.19.36 hash=fd5dffb1d8b3a9428fc63b42dc31c7620165cb46a76e0fe313eb1d41ef4d0f69
	url=https://github.com/MetaCubeX/mihomo/releases/download/$version/mihomo-linux-amd64-compatible-$version.gz ;;
xray)
	version=v26.12.31 hash=0bbcb82064445b3bac014f36769a5edb0450572648663980b37348c4ecd2b6dd
	url=https://github.com/XTLS/Xray-core/releases/download/$version/Xray-linux-64.zip ;;
*) echo "usage: $0 mihomo|xray" >&2; exit 2 ;;
esac
out=$cache/$1-$version file=$cache/$(basename "$url")
mkdir -p "$cache"
if [ ! -x "$out" ]; then
	[ -f "$file" ] || { curl -fsSL --retry 3 -o "$file.part" "$url" && mv "$file.part" "$file"; }
	echo "$hash  $file" | sha256sum -c --quiet >&2 || { rm -f "$file"; exit 1; }
	case $file in *.gz) gzip -dc "$file" >"$out.part" ;; *.zip) python3 -I -c 'import sys,zipfile; sys.stdout.buffer.write(zipfile.ZipFile(sys.argv[1]).read("xray"))' "$file" >"$out.part" ;; esac
	chmod 755 "$out.part"; mv "$out.part" "$out"
fi
echo "$out"
