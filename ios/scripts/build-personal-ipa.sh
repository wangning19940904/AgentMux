#!/bin/bash
set -euo pipefail

if [[ $# != 1 || $1 != *.ipa || -d $1 ]]; then
    echo "Usage: $0 OUTPUT.ipa" >&2
    exit 2
fi

ios_dir=$(cd "$(dirname "$0")/.." && pwd)
output_dir=$(cd "$(dirname "$1")" && pwd)
output="$output_dir/$(basename "$1")"
xcrun --sdk iphoneos --show-sdk-path >/dev/null

work=$(mktemp -d "${TMPDIR:-/tmp}/agentmux-ios.XXXXXXXX")
staging=
trap 'rm -rf "$work"; if [[ -n $staging ]]; then rm -rf "$staging"; fi' EXIT

# Xcode may create project workspaces and package metadata beside its inputs.
mkdir "$work/ios"
rsync -a --exclude='.build' --exclude='.swiftpm' --exclude='xcuserdata' \
    "$ios_dir/AgentMux" "$ios_dir/AgentMux.xcodeproj" "$ios_dir/AgentMuxKit" \
    "$ios_dir/AgentMux-Info.plist" "$work/ios/"

xcodebuild -project "$work/ios/AgentMux.xcodeproj" -scheme AgentMux \
    -configuration Release -destination 'generic/platform=iOS' -sdk iphoneos \
    -derivedDataPath "$work/build" CODE_SIGNING_ALLOWED=NO CODE_SIGN_ENTITLEMENTS= \
    'SWIFT_ACTIVE_COMPILATION_CONDITIONS=$(inherited) AGENTMUX_PERSONAL_SIGNING' build

app_path=Payload/AgentMux.app
mkdir "$work/Payload"
mv "$work/build/Build/Products/Release-iphoneos/AgentMux.app" "$work/$app_path"
staging=$(mktemp -d "$output_dir/.agentmux-ipa.XXXXXXXX")
archive="$staging/AgentMux.ipa"
ditto -c -k --norsrc --keepParent "$work/Payload" "$archive"
unzip -q "$archive" -d "$work/check"

app="$work/check/$app_path"
plist="$app/Info.plist"
plutil -lint "$plist"
plist_value() { /usr/libexec/PlistBuddy -c "Print :$1" "$plist"; }
require() { "$@" || { echo "IPA validation failed: $*" >&2; exit 1; }; }

require test "$(plist_value CFBundlePackageType)" = APPL
require test "$(plist_value CFBundleIdentifier)" = com.agentmux.mobile
require test "$(plist_value CFBundleSupportedPlatforms:0)" = iPhoneOS
require test "$(plist_value MinimumOSVersion)" = 17.0
require test "$(plist_value CFBundleURLTypes:0:CFBundleURLSchemes:0)" = agentmux
executable="$app/$(plist_value CFBundleExecutable)"
require test -x "$executable"
xcrun lipo "$executable" -verify_arch arm64
xcrun otool -arch arm64 -hv "$executable" > "$work/header.txt"
require grep -Eq '[[:space:]]EXECUTE[[:space:]]' "$work/header.txt"
xcrun vtool -arch arm64 -show-build "$executable" > "$work/macho.txt"
require grep -Eq '^[[:space:]]*platform IOS$' "$work/macho.txt"
require grep -Eq '^[[:space:]]*minos 17\.0(\.0)?$' "$work/macho.txt"
require test ! -e "$app/embedded.mobileprovision"
if codesign -d "$app" 2>/dev/null; then
    codesign -d --entitlements - --xml "$app" > "$work/entitlements" 2>/dev/null
    if [[ -s $work/entitlements ]] && /usr/libexec/PlistBuddy -c 'Print :aps-environment' "$work/entitlements" >/dev/null 2>&1; then
        echo "The personal IPA unexpectedly requests APNs." >&2
        exit 1
    fi
fi

mv -f "$archive" "$output"
echo "Personal IPA ready for signing with AltServer: $output"
