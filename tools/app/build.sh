#!/bin/sh
# Build ONVIF.app around a prebuilt onvif-ui binary, and optionally a DMG.
#
#   tools/app/build.sh -v 0.3.0 -ui path/to/onvif-ui -o dist [-dmg]
#
# The app is a universal (arm64 + x86_64) Swift binary with an AppKit window
# and a WKWebView. It is signed ad hoc. onvif-ui should be a universal,
# cgo-free build of tools/ui; it is copied into Contents/MacOS unchanged
# apart from the ad-hoc signature.
set -eu

here=$(cd "$(dirname "$0")" && pwd)
version=""
ui=""
out=""
dmg=0
while [ $# -gt 0 ]; do
  case "$1" in
    -v) version=$2; shift 2 ;;
    -ui) ui=$2; shift 2 ;;
    -o) out=$2; shift 2 ;;
    -dmg) dmg=1; shift ;;
    *) echo "build.sh: unknown argument $1" >&2; exit 2 ;;
  esac
done
if [ -z "$version" ] || [ -z "$ui" ] || [ -z "$out" ]; then
  echo "usage: build.sh -v VERSION -ui ONVIF_UI_BINARY -o OUTDIR [-dmg]" >&2
  exit 2
fi
version=${version#v}
# CFBundleVersion takes only digits and dots: 0.3.0-rc.1 becomes 0.3.0.
build=$(printf '%s' "$version" | sed -E 's/^([0-9]+(\.[0-9]+)*).*/\1/')
case "$build" in
  [0-9]*) ;;
  *) build=0 ;;
esac

mkdir -p "$out"
out=$(cd "$out" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

app="$out/ONVIF.app"
rm -rf "$app"
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources"

for arch in arm64 x86_64; do
  xcrun swiftc -O -swift-version 5 \
    -target "$arch-apple-macos11.0" \
    -framework AppKit -framework WebKit \
    -o "$work/ONVIF-$arch" "$here/main.swift"
done
lipo -create -output "$app/Contents/MacOS/ONVIF" "$work/ONVIF-arm64" "$work/ONVIF-x86_64"

cp "$ui" "$app/Contents/MacOS/onvif-ui"
chmod 755 "$app/Contents/MacOS/onvif-ui"

sed -e "s/@VERSION@/$version/" -e "s/@BUILD@/$build/" "$here/Info.plist" > "$app/Contents/Info.plist"
plutil -lint "$app/Contents/Info.plist" >/dev/null
printf 'APPL????' > "$app/Contents/PkgInfo"

set_icon="$work/AppIcon.iconset"
mkdir -p "$set_icon"
for size in 16 32 128 256 512; do
  sips -z "$size" "$size" "$here/icon.png" --out "$set_icon/icon_${size}x${size}.png" >/dev/null
  double=$((size * 2))
  sips -z "$double" "$double" "$here/icon.png" --out "$set_icon/icon_${size}x${size}@2x.png" >/dev/null
done
iconutil -c icns -o "$app/Contents/Resources/AppIcon.icns" "$set_icon"

codesign --force --sign - "$app/Contents/MacOS/onvif-ui"
codesign --force --sign - "$app"
codesign --verify --strict "$app"
echo "$app"

if [ "$dmg" = 1 ]; then
  stage="$work/dmg"
  mkdir -p "$stage"
  cp -R "$app" "$stage/"
  ln -s /Applications "$stage/Applications"
  image="$out/ONVIF-$version.dmg"
  rm -f "$image"
  hdiutil create -volname ONVIF -srcfolder "$stage" -fs HFS+ -format UDZO -ov "$image" >/dev/null
  hdiutil verify "$image" >/dev/null
  echo "$image"
fi
