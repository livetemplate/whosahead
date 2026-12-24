#!/bin/sh
# Fetches the livetemplate browser client that matches the livetemplate
# module in go.mod, so the binary serves it itself and needs no CDN.
# Run it after upgrading livetemplate; a test fails until you do.
set -eu
cd "$(dirname "$0")/.."

version=$(GOWORK=off go doc github.com/livetemplate/livetemplate.ClientVersion |
	sed -n 's/^const ClientVersion = "\(.*\)"$/\1/p')
if [ -z "$version" ]; then
	echo "cannot read livetemplate.ClientVersion" >&2
	exit 1
fi

base="https://cdn.jsdelivr.net/npm/@livetemplate/client@$version"
curl -fsSL "$base/dist/livetemplate-client.browser.js" -o static/livetemplate-client.js
curl -fsSL "$base/livetemplate.css" -o static/livetemplate.css
curl -fsSL "$base/LICENSE" -o static/livetemplate-client.LICENSE
printf '%s\n' "$version" >static/CLIENT_VERSION
echo "vendored @livetemplate/client $version"
