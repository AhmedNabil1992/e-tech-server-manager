#!/usr/bin/env bash
# Install the reviewed binary, never workloads. Does not start any service.
set -euo pipefail
umask 077
cd "$(dirname "$0")/.."
die() { printf '%s\n' "$*" >&2; exit 1; }
[[ $EUID == 0 ]] || die "Run with sudo."
[[ -d /run/systemd/system ]] || die "A Linux systemd host is required."
role="${1:-}"; shift || true
[[ "$role" == core || "$role" == agent ]] || die "Usage: install-native.sh core --vpn-ip IP | agent --allow IP --bind IP [--port 7443]"
allow= bind= vpn= port=7443
while (($#)); do
  [[ $# -ge 2 ]] || die "Missing argument for $1"
  case "$1" in
    --allow) allow="$2" ;;
    --bind) bind="$2" ;;
    --vpn-ip) vpn="$2" ;;
    --port) port="$2" ;;
    *) die "Unknown option $1" ;;
  esac
  shift 2
done
private_ip() {
  local a b c d
  [[ "$1" =~ ^([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})\.([0-9]{1,3})$ ]] || return 1
  a=$((10#${BASH_REMATCH[1]})); b=$((10#${BASH_REMATCH[2]})); c=$((10#${BASH_REMATCH[3]})); d=$((10#${BASH_REMATCH[4]}))
  [[ "$1" == "$a.$b.$c.$d" ]] && ((a<=255 && b<=255 && c<=255 && d<=255)) &&
   ((a==10 || (a==172 && b>=16 && b<=31) || (a==192 && b==168)))
}
local_ip() { ip -o -4 addr show | awk '{print $4}' | cut -d/ -f1 | grep -Fxq -- "$1"; }
if [[ "$role" == core ]]; then
  private_ip "$vpn" && local_ip "$vpn" || die "Supply the core's assigned private SoftEther IPv4 address."
  unit=etech-gate
else
  private_ip "$allow" && private_ip "$bind" && local_ip "$bind" || die "Supply the core VPN IPv4 and this host's assigned VPN IPv4."
  [[ "$port" =~ ^[1-9][0-9]{3,4}$ ]] && ((port>=1024 && port<=65535 && port!=80 && port!=443)) || die "Use an unprivileged TCP port."
  unit=etech-agent
fi
conf="/etc/$unit"; bin="/usr/local/lib/etech-server-manager/$unit"; envfile="$conf/config.env"
[[ ! -e "$envfile" && ! -e "/etc/systemd/system/$unit.service" && ! -e "$bin" ]] || die "Installation already exists; follow the documented upgrade process."
# Refuse to reuse a pre-existing account or state directory of unknown provenance.
! getent passwd "$unit" >/dev/null || die "Account $unit exists; review before proceeding."
! getent group "$unit" >/dev/null || die "Group $unit exists; review before proceeding."
[[ ! -e "/var/lib/$unit" && ! -e "$conf" ]] || die "State or config path exists; review before proceeding."
[[ -f "dist/$unit" && -f dist/SHA256SUMS ]] || die "Build/transfer the reviewed native binaries first (scripts/build-native.sh)."
(cd dist && sha256sum --check --strict SHA256SUMS)
read -rsp "$( [[ "$role" == core ]] && echo 'New admin password (20-72 letters/digits/._-): ' || echo 'Pairing token from the core: ' )" secret </dev/tty
printf '\n'
if [[ "$role" == core ]]; then
  [[ "$secret" =~ ^[A-Za-z0-9._-]{20,72}$ ]] || die "Choose a strong password with 20-72 allowed characters (e.g. a generated hex password)."
else
  [[ "$secret" =~ ^[A-Za-z0-9._-]{40,500}$ ]] || die "Invalid pairing token format."
fi
useradd --system --user-group --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin "$unit"
install -d -m 0755 /usr/local/lib/etech-server-manager
install -o root -g root -m 0755 "dist/$unit" "$bin"
install -d -m 0750 -o root -g "$unit" "$conf"
install -m 0600 -o root -g root /dev/null "$envfile"
{
  echo GATE_NATIVE=on
  echo GATE_MONITOR_ONLY=on
  echo GATE_PANEL_UPDATES=off
  echo "GATE_DATA_DIR=/var/lib/$unit"
  echo GATE_SAMPLE_INTERVAL=15s
  echo 'GATE_SERVICES='
  echo 'GATE_DISKS='
  if [[ "$role" == core ]]; then
    echo 'GATE_LISTEN=127.0.0.1:7070'
    echo "GATE_FLEET_VPN_IP=$vpn"
    echo GATE_ADMIN_USER=admin
    echo "GATE_ADMIN_PASSWORD=$secret"
  else
    echo "GATE_AGENT_BIND=$bind"
    echo "GATE_AGENT_LISTEN=$bind:$port"
    echo "GATE_AGENT_ALLOW=$allow"
    echo "GATE_AGENT_TOKEN=$secret"
  fi
} > "$envfile"
unset secret
install -m 0644 "deploy/native/$unit.service" "/etc/systemd/system/$unit.service"
systemctl daemon-reload
printf 'Installed %s without starting it. Edit %s, verify VPN/firewall, then run: sudo systemctl enable --now %s\n' "$unit" "$envfile" "$unit"
