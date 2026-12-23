#!/bin/sh
# Fetches the MIBs in mibs/modules anew: the standard ones Juniper ships
# with Junos, and the four that IANA adds numbers to between releases of
# Junos, from IANA. Each file gets the name of the module in it. For newer
# ones, change the version: Juniper links them from
# https://www.juniper.net/documentation/software/junos/
#
# Look through the diff before you commit it. A name that has changed
# changes what the worker sends.
set -eu

junos=junos252/juniper-mibs-25.2R1.9.zip
iana="ianaiftype-mib ianaiprouteprotocol-mib ianaaddressfamilynumbers-mib ianagmplstc-mib"

modules=$(cd "$(dirname "$0")/../mibs/modules" && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

curl -fsSL -o "$tmp/junos.zip" "https://www.juniper.net/documentation/software/junos/$junos"
unzip -q "$tmp/junos.zip" 'StandardMibs/*' -d "$tmp"
mkdir "$tmp/iana"
for name in $iana; do
	# Some have DOS line endings. If curl fails, the check below stops us.
	curl -fsSL "https://www.iana.org/assignments/$name/$name" | tr -d '\r' >"$tmp/iana/$name"
done

for f in "$tmp"/StandardMibs/* "$tmp"/iana/*; do
	module=$(LC_ALL=C awk '/DEFINITIONS.*BEGIN/ { print $1; exit }' "$f")
	case $module in
	'' | */*) echo "no usable module name in $f: '$module'" >&2; exit 1 ;;
	esac
	cp "$f" "$modules/$module"
done
echo "$(ls "$modules" | wc -l) modules in $modules"
