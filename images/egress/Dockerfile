# Egress proxy for Saga jobs: containers in the internal network saga-jobs reach the
# internet only through this proxy – and never the host or private networks.
# Two layers: tinyproxy blocks names, iptables blocks private target IPs (even
# when a public name points to a private IP, e.g. nip.io).
FROM alpine:3.20
RUN apk add --no-cache tinyproxy iptables
COPY tinyproxy.conf /etc/tinyproxy/tinyproxy.conf
COPY sperre /etc/tinyproxy/sperre
COPY start.sh /start.sh
RUN chmod +x /start.sh
EXPOSE 8888
CMD ["/start.sh"]
