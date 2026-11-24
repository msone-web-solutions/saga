# Ausgangs-Proxy für Saga-Jobs: Container im internen Netz saga-jobs erreichen das
# Internet nur über diesen Proxy – und nie den Rechner oder private Netze.
# Zwei Schichten: tinyproxy sperrt Namen, iptables sperrt private Ziel-IPs (auch
# wenn ein öffentlicher Name auf eine private IP zeigt, z. B. nip.io).
FROM alpine:3.20
RUN apk add --no-cache tinyproxy iptables
COPY tinyproxy.conf /etc/tinyproxy/tinyproxy.conf
COPY sperre /etc/tinyproxy/sperre
COPY start.sh /start.sh
RUN chmod +x /start.sh
EXPOSE 8888
CMD ["/start.sh"]
