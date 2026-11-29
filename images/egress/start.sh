#!/bin/sh
# Needs --cap-add NET_ADMIN. Without the firewall the proxy does not start (better no network than an open one).
# SAGA_SPERRE: more targets (IP or network, separated by spaces) that jobs never
# reach – set by the runner: the host's own addresses plus -egress-block.
set -e
iptables -F OUTPUT
iptables -A OUTPUT -o lo -j ACCEPT
iptables -A OUTPUT -m state --state ESTABLISHED,RELATED -j ACCEPT
# DNS only to this container's name servers (Docker Desktop, systemd-resolved, company DNS).
for ns in $(awk '/^nameserver/ {print $2}' /etc/resolv.conf | grep -v ':'); do
  iptables -A OUTPUT -p udp --dport 53 -d "$ns" -j ACCEPT
  iptables -A OUTPUT -p tcp --dport 53 -d "$ns" -j ACCEPT
done
for ziel in ${SAGA_SPERRE:-}; do
  case "$ziel" in *:*) continue ;; esac   # IPv6 is blocked entirely anyway
  iptables -A OUTPUT -d "$ziel" -j REJECT
done
for netz in 10.0.0.0/8 172.16.0.0/12 192.168.0.0/16 169.254.0.0/16 100.64.0.0/10 127.0.0.0/8 0.0.0.0/8 224.0.0.0/4 240.0.0.0/4; do
  iptables -A OUTPUT -d "$netz" -j REJECT
done
ip6tables -P OUTPUT DROP 2>/dev/null || true
exec tinyproxy -d -c /etc/tinyproxy/tinyproxy.conf
