#!/usr/bin/env bash
# Restart the Awexa voice chain in the right order, on the N5050 laptop:
#   1. the echo-stt speech bridge (Wyoming, TCP 10300)
#   2. Home Assistant (asked through its own API, so it shuts down cleanly)
# and wait until each answers again. The Echo reconnects by itself once Home Assistant is back.
#
# Needs a Home Assistant long-lived token in ~/.config/awexa/ha-token (mode 600):
#   HA > your profile > Security > Long-lived access tokens > Create
#   mkdir -p ~/.config/awexa && nano ~/.config/awexa/ha-token && chmod 600 ~/.config/awexa/ha-token
#
# Usage: ./restart-awexa.sh            (HA=http://<address>:8123 ./restart-awexa.sh to use another address)
set -uo pipefail
HA=${HA:-http://192.168.122.93:8123}
TOKEN_FILE=${TOKEN_FILE:-$HOME/.config/awexa/ha-token}
[ -r "$TOKEN_FILE" ] || { echo "No token at $TOKEN_FILE (see the top of this script)"; exit 1; }
TOKEN=$(cat "$TOKEN_FILE")

echo "Restarting the speech bridge..."
sudo systemctl restart echo-stt-bridge
for _ in $(seq 1 60); do
  (exec 3<>/dev/tcp/127.0.0.1/10300) 2>/dev/null && { echo "  bridge is listening on 10300"; break; }
  sleep 1
done

if ! sudo virsh domstate haos 2>/dev/null | grep -q running; then
  echo "The haos VM isn't running; starting it..."
  sudo virsh start haos
else
  echo "Restarting Home Assistant..."
  curl -s -o /dev/null -X POST -H "Authorization: Bearer $TOKEN" "$HA/api/services/homeassistant/restart"
fi
sleep 20
for _ in $(seq 1 100); do
  if curl -fs -o /dev/null -H "Authorization: Bearer $TOKEN" "$HA/api/"; then
    echo "  Home Assistant is back"
    exit 0
  fi
  sleep 3
done
echo "  Home Assistant didn't answer within 5 minutes. Check: sudo virsh list --all, then the VM console (virt-manager or Cockpit)."
exit 1
