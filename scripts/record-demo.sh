#!/bin/sh
# Records docs/demo.gif, the picture at the top of the README, from the
# running app: a browser test saves frames of a phone and a big screen, and
# ImageMagick puts each pair side by side and joins them.
#
# Needs Chrome and ImageMagick (magick). Run it with Docker stopped: the
# test sizes its browser windows, which Chrome in Docker does not do well.
set -eu
cd "$(dirname "$0")/.."

frames=dist/demo-frames
mkdir -p "$frames" docs
rm -f "$frames"/*.png

WHOSAHEAD_DEMO_FRAMES="$PWD/$frames" go test -run TestRecordDemo -count=1 ./scoreboard

for phone in "$frames"/*-phone.png; do
	pair=${phone%-phone.png}
	magick \( "$phone" -resize x600 \) \( "$pair-screen.png" -resize x480 \) \
		-background '#10141c' -gravity center +smush 28 -bordercolor '#10141c' -border 20 "$pair-both.png"
done
magick -delay 20 -loop 0 "$frames"/*-both.png +dither +remap -layers Optimize docs/demo.gif
ls -lh docs/demo.gif
