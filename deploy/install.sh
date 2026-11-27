#!/bin/bash
# Installiert Saga auf Debian/Ubuntu (systemd). Aufruf als root im entpackten Paket:
#   ./install.sh                 Server und Runner auf diesem Rechner
#   ./install.sh --nur-runner    nur ein Runner (Server-Adresse danach in saga-runner.service eintragen)
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "bitte als root ausführen" >&2; exit 1; }
cd "$(dirname "$0")"
arch=$(dpkg --print-architecture 2>/dev/null || uname -m)
case "$arch" in amd64|x86_64) bin=saga-linux-amd64 ;; arm64|aarch64) bin=saga-linux-arm64 ;; *) echo "Architektur $arch nicht unterstützt" >&2; exit 1 ;; esac
nur_runner=0; [ "${1:-}" = "--nur-runner" ] && nur_runner=1

apt-get install -y --no-install-recommends git ca-certificates >/dev/null
install -m 0755 "$bin" /usr/local/bin/saga
install -d -m 0755 /usr/share/saga /usr/share/doc/saga
cp -r images /usr/share/saga/
cp docs/*.md /usr/share/doc/saga/ 2>/dev/null || true
install -d -m 0750 /etc/saga

if [ $nur_runner = 0 ]; then
	id saga >/dev/null 2>&1 || useradd --system --home /var/lib/saga --shell /usr/sbin/nologin saga
	install -d -m 0700 -o saga -g saga /var/lib/saga
	install -d -m 0700 -o saga -g saga /var/backups/saga
	chgrp saga /etc/saga
	# Schlüssel der Secrets: getrennt vom Datenordner, nie mitsichern.
	if [ ! -s /etc/saga/geheim.key ]; then
		head -c 32 /dev/urandom | base64 > /etc/saga/geheim.key
		chown root:saga /etc/saga/geheim.key; chmod 0440 /etc/saga/geheim.key
		echo "Neuer Schlüssel /etc/saga/geheim.key – JETZT getrennt sichern (Passwortmanager, Tresor)."
	fi
	install -m 0644 systemd/saga.service systemd/saga-sicherung.service systemd/saga-sicherung.timer /etc/systemd/system/
fi

if command -v docker >/dev/null; then
	id saga-runner >/dev/null 2>&1 || useradd --system --home /var/lib/saga-runner --shell /usr/sbin/nologin -G docker saga-runner
	install -d -m 0700 -o saga-runner -g saga-runner /var/lib/saga-runner
	install -m 0644 systemd/saga-runner.service /etc/systemd/system/
	if [ $nur_runner = 0 ] && [ ! -s /etc/saga/runner.token ]; then
		# Der Benutzer saga darf nicht nach /etc/saga schreiben: Token in seinem Datenordner
		# erzeugen und als root an seinen Platz legen.
		sudo -u saga HOME=/var/lib/saga /usr/local/bin/saga token neu -data /var/lib/saga -name "runner-$(hostname -s)" -rollen runner -datei /var/lib/saga/runner.token.tmp
		mv /var/lib/saga/runner.token.tmp /etc/saga/runner.token
		chown root:saga-runner /etc/saga/runner.token; chmod 0440 /etc/saga/runner.token
	fi
else
	echo "Hinweis: kein Docker – Runner nicht eingerichtet (Jobs laufen nur in Containern)."
fi

systemctl daemon-reload
if [ $nur_runner = 0 ]; then
	systemctl enable --now saga.service saga-sicherung.timer
	echo
	echo "Saga läuft auf 127.0.0.1:7420. Als Nächstes:"
	echo "  1. -hosts und TLS-Proxy einrichten (deploy/proxy), dann systemctl restart saga"
	echo "  2. Admin anlegen: sudo -u saga /usr/local/bin/saga nutzer neu -data /var/lib/saga -name <name> -admin -adresse https://saga.firma.de"
fi
command -v docker >/dev/null && systemctl enable --now saga-runner.service || true
