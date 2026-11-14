#!/bin/sh
# Point the Home Assistant packages at a different Echo (or another ESPHome speaker).
#   ./set-echo.sh echo_dot_3_ab12cd
# The id is the middle part of its entities, e.g. light.echo_dot_3_ab12cd_light_ring.
set -eu
new="${1:?usage: ./set-echo.sh <device id, e.g. echo_dot_3_ab12cd>}"
cd "$(dirname "$0")/packages"
old="$(grep -oh 'echo_dot_3_[0-9a-f]\{6\}' *.yaml | head -1)"
[ -n "$old" ] || { echo "no Echo id found in packages/"; exit 1; }
[ "$old" = "$new" ] && { echo "already $new"; exit 0; }
sed -i "s/$old/$new/g" *.yaml
echo "packages now use $new (was $old)"
