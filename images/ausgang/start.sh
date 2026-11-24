#!/bin/sh
# Braucht --cap-add NET_ADMIN. Ohne Firewall startet der Proxy nicht (lieber kein Netz als ein offenes).
set -e
iptables -F OUTPUT
iptables -A OUTPUT -o lo -j ACCEPT
iptables -A OUTPUT -m state --state ESTABLISHED,RELATED -j ACCEPT
iptables -A OUTPUT -p udp --dport 53 -d 192.168.65.0/24 -j ACCEPT   # DNS über Docker Desktop
iptables -A OUTPUT -p tcp --dport 53 -d 192.168.65.0/24 -j ACCEPT
for netz in 10.0.0.0/8 172.16.0.0/12 192.168.0.0/16 169.254.0.0/16 100.64.0.0/10 127.0.0.0/8 0.0.0.0/8; do
  iptables -A OUTPUT -d "$netz" -j REJECT
done
ip6tables -P OUTPUT DROP 2>/dev/null || true
exec tinyproxy -d -c /etc/tinyproxy/tinyproxy.conf
