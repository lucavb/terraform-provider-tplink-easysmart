#!/usr/bin/env bash
# Round-2 evidence collector for cfg-format decode.
# Captures the pages NOT covered by collect-switching/qos-evidence.sh
# plus a fresh config backup baseline.
#
# Usage:
#   TPLINK_EASYSMART_USERNAME=admin TPLINK_EASYSMART_PASSWORD=... \
#     TPLINK_EASYSMART_HOST=<ip-or-hostname> bash research/collect-config-decode-evidence.sh
set -euo pipefail

require_env() {
  local name="$1"
  if [[ -z "${!name:-}" ]]; then
    echo "ERROR: $name is not set" >&2
    exit 1
  fi
}
require_env TPLINK_EASYSMART_USERNAME
require_env TPLINK_EASYSMART_PASSWORD
require_env TPLINK_EASYSMART_HOST

BASE_URL="http://${TPLINK_EASYSMART_HOST%/}"
TS="$(date +%Y%m%d-%H%M%S)"
OUT_DIR="${TPLINK_EASYSMART_OUTPUT_DIR:-$PWD/research/wip/config-decode-capture-${TS}}"
mkdir -p "$(dirname "$OUT_DIR")"
mkdir -p "$OUT_DIR/bodies" "$OUT_DIR/meta"
COOKIE_JAR="$OUT_DIR/cookies.txt"
touch "$COOKIE_JAR"

fetch() {
  local path="$1" name
  name="$(basename "$path")"
  local code
  code="$(curl -s -o "$OUT_DIR/bodies/$name" \
    -w '%{http_code}' \
    --max-time 15 \
    --cookie "$COOKIE_JAR" --cookie-jar "$COOKIE_JAR" \
    "$BASE_URL$path")" || code="000"
  echo "  $name -> HTTP $code ($(stat -f%z "$OUT_DIR/bodies/$name" 2>/dev/null || stat -c%s "$OUT_DIR/bodies/$name") bytes)"
  echo "$code" > "$OUT_DIR/meta/$name.status.txt"
}

echo "== login =="
curl -s --max-time 15 \
  --cookie "$COOKIE_JAR" --cookie-jar "$COOKIE_JAR" \
  --data-urlencode "username=$TPLINK_EASYSMART_USERNAME" \
  --data-urlencode "password=$TPLINK_EASYSMART_PASSWORD" \
  --data-urlencode "cpassword=" \
  --data-urlencode "logon=Login" \
  -o /dev/null \
  "$BASE_URL/logon.cgi"
echo "  logged in"

echo "== pages =="
fetch "/SystemInfoRpm.htm"
fetch "/IpSettingRpm.htm"
fetch "/Vlan8021QRpm.htm"
fetch "/Vlan8021QPvidRpm.htm"
fetch "/VlanMtuRpm.htm"
fetch "/VlanPortBasicRpm.htm"

echo "== fresh config backup baseline =="
curl -s --max-time 30 \
  --cookie "$COOKIE_JAR" \
  -o "$OUT_DIR/cfg_baseline.bin" \
  "$BASE_URL/config_back.cgi?btnBackup=Backup+Config"
echo "  cfg_baseline.bin -> $(stat -f%z "$OUT_DIR/cfg_baseline.bin" 2>/dev/null || stat -c%s "$OUT_DIR/cfg_baseline.bin") bytes"

echo
echo "DONE -> $OUT_DIR"
echo "If you changed any setting since the last backup, also grab:"
echo "  curl -b '$COOKIE_JAR' '$BASE_URL/config_back.cgi?btnBackup=Backup+Config' -o cfg_change.bin"
