#!/usr/bin/env bash
# internet (9.9.9.2) --- router (miniupnpd) --- pc (192.168.77.2), as separate
# networks inside one Linux machine. Needs root and miniupnpd-nftables.
set -euo pipefail
TEST=$(realpath "$1"); W=$(mktemp -d)
cleanup() { kill "${D:-}" 2>/dev/null || true; for n in internet router pc; do ip netns del $n 2>/dev/null || true; done; }
trap cleanup EXIT
for n in internet router pc; do ip netns add $n; ip -n $n link set lo up; done
ip link add wan0 netns router type veth peer name eth0 netns internet
ip link add lan0 netns router type veth peer name eth0 netns pc
ip -n internet addr add 9.9.9.2/24 dev eth0; ip -n internet link set eth0 up
ip -n router addr add 9.9.9.1/24 dev wan0; ip -n router link set wan0 up
ip -n router addr add 192.168.77.1/24 dev lan0; ip -n router link set lan0 up
ip -n pc addr add 192.168.77.2/24 dev eth0; ip -n pc link set eth0 up
ip -n pc route add default via 192.168.77.1
ip netns exec router sysctl -qw net.ipv4.ip_forward=1
ip netns exec router nft -f - <<'NFT'
table inet filter {
  chain forward { type filter hook forward priority 0; policy drop; ct state established,related accept; iifname "lan0" accept; jump miniupnpd; }
  chain miniupnpd { }
  chain prerouting { type nat hook prerouting priority -100; policy accept; jump prerouting_miniupnpd; }
  chain postrouting { type nat hook postrouting priority 100; policy accept; jump postrouting_miniupnpd; oifname "wan0" masquerade; }
  chain prerouting_miniupnpd { }
  chain postrouting_miniupnpd { }
}
NFT
cat >"$W/conf" <<'CONF'
ext_ifname=wan0
listening_ip=lan0
http_port=5000
enable_natpmp=yes
enable_upnp=yes
secure_mode=no
system_uptime=yes
uuid=00000000-0000-0000-0000-000000000001
upnp_table_name=filter
upnp_nat_table_name=filter
upnp_forward_chain=miniupnpd
upnp_nat_chain=prerouting_miniupnpd
upnp_nat_postrouting_chain=postrouting_miniupnpd
allow 1024-65535 192.168.77.0/24 1024-65535
deny 0-65535 0.0.0.0/0 0-65535
CONF
ip netns exec router miniupnpd -d -f "$W/conf" -P "$W/pid" >"$W/log" 2>&1 & D=$!
sleep 2
ip netns exec pc "$TEST" -test.run RealRouter -test.v -test.timeout 60s || { tail -60 "$W/log"; ip netns exec router nft list ruleset; exit 1; }
