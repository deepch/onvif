#!/bin/sh
# Run in tools/ui with ffmpeg, Chrome, Node and playwright-core installed.
set -eu
CODEC_FIXTURES=$(mktemp -d)
export CODEC_FIXTURES
trap 'rm -rf "$CODEC_FIXTURES"' EXIT
for width in 320 480 640; do
  ffmpeg -loglevel error -f lavfi -i "testsrc2=size=${width}x240:rate=15" -f lavfi -i sine=frequency=440:sample_rate=48000 -c:a aac -t 2 -c:v libx264 -bf 0 -g 15 "$CODEC_FIXTURES/$width.mp4"
done
go test -count=1 -run '^Test(Codec|Archive|Batch)Browser$'
node testdata/codec.cjs
