#!/bin/bash
# Installs Saga on Debian/Ubuntu (systemd). Run as root inside the unpacked package:
#   ./install.sh                 server and runner on this machine
#   ./install.sh --runner-only   runner only (then set the server URL in saga-runner.service)
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "please run as root" >&2; exit 1; }
cd "$(dirname "$0")"
arch=$(dpkg --print-architecture 2>/dev/null || uname -m)
case "$arch" in amd64|x86_64) bin=saga-linux-amd64 ;; arm64|aarch64) bin=saga-linux-arm64 ;; *) echo "architecture $arch not supported" >&2; exit 1 ;; esac
runner_only=0

# unit_installieren: Eine vorhandene Unit enthält oft eigene Optionen (Hostname, LDAP, Proxy) –
# beim Update nicht überschreiben, sondern die neue Fassung daneben legen.
unit_installieren() {
	if [ -e "/etc/systemd/system/$1" ] && ! cmp -s "systemd/$1" "/etc/systemd/system/$1"; then
		install -m 0644 "systemd/$1" "/etc/systemd/system/$1.new"
		echo "Kept your /etc/systemd/system/$1 – the new version is in $1.new; compare and merge your options."
	else
		install -m 0644 "systemd/$1" /etc/systemd/system/
	fi
}

case "${1:-}" in
	--runner-only) runner_only=1 ;;
	--nur-runner) runner_only=1; echo 'install.sh: "--nur-runner" is deprecated, use "--runner-only"' >&2 ;;
	"") ;;
	*) echo "usage: ./install.sh [--runner-only]" >&2; exit 2 ;;
esac

apt-get install -y --no-install-recommends git ca-certificates >/dev/null
install -m 0755 "$bin" /usr/local/bin/saga
install -d -m 0755 /usr/share/saga /usr/share/doc/saga
rm -rf /usr/share/saga/images/ausgang # renamed to images/egress
cp -r images /usr/share/saga/
cp docs/*.md /usr/share/doc/saga/ 2>/dev/null || true
install -d -m 0750 /etc/saga

if [ $runner_only = 0 ]; then
	id saga >/dev/null 2>&1 || useradd --system --home /var/lib/saga --shell /usr/sbin/nologin saga
	install -d -m 0700 -o saga -g saga /var/lib/saga
	install -d -m 0700 -o saga -g saga /var/backups/saga
	chgrp saga /etc/saga
	# Key for secrets: kept apart from the data dir, never backed up with it.
	# A dangling link from an earlier attempt would make ln fail.
	if [ -L /etc/saga/secret.key ] && [ ! -e /etc/saga/secret.key ]; then rm -f /etc/saga/secret.key; fi
	if [ ! -e /etc/saga/secret.key ] && [ -s /etc/saga/geheim.key ]; then
		# Older install: keep using the existing key under its new name.
		ln -s geheim.key /etc/saga/secret.key
		echo "Existing key /etc/saga/geheim.key kept (linked as /etc/saga/secret.key)."
	fi
	if [ ! -s /etc/saga/secret.key ]; then
		head -c 32 /dev/urandom | base64 > /etc/saga/secret.key
		chown root:saga /etc/saga/secret.key; chmod 0440 /etc/saga/secret.key
		echo "New key /etc/saga/secret.key – back it up separately NOW (password manager, vault)."
	fi
	# Older install: the backup units were called saga-sicherung.*
	if [ -e /etc/systemd/system/saga-sicherung.timer ]; then
		systemctl disable --now saga-sicherung.timer 2>/dev/null || true
		rm -f /etc/systemd/system/saga-sicherung.service /etc/systemd/system/saga-sicherung.timer
	fi
	install -m 0644 systemd/saga-backup.service systemd/saga-backup.timer /etc/systemd/system/
	unit_installieren saga.service
fi

if command -v docker >/dev/null; then
	id saga-runner >/dev/null 2>&1 || useradd --system --home /var/lib/saga-runner --shell /usr/sbin/nologin -G docker saga-runner
	install -d -m 0700 -o saga-runner -g saga-runner /var/lib/saga-runner
	unit_installieren saga-runner.service
	if [ $runner_only = 0 ] && [ ! -s /etc/saga/runner.token ]; then
		# User saga may not write to /etc/saga: create the token in its data dir
		# and move it into place as root.
		sudo -u saga HOME=/var/lib/saga /usr/local/bin/saga token new -data /var/lib/saga -name "runner-$(hostname -s)" -roles runner -file /var/lib/saga/runner.token.tmp
		mv /var/lib/saga/runner.token.tmp /etc/saga/runner.token
		chown root:saga-runner /etc/saga/runner.token; chmod 0440 /etc/saga/runner.token
	fi
else
	echo "Note: no Docker – runner not set up (jobs only run in containers)."
fi

systemctl daemon-reload
if [ $runner_only = 0 ]; then
	systemctl enable --now saga.service saga-backup.timer
	echo
	echo "Saga is running on 127.0.0.1:7420. Next:"
	echo "  1. set -hosts and a TLS proxy (deploy/proxy), then systemctl restart saga"
	echo "  2. create an admin: sudo -u saga /usr/local/bin/saga user new -data /var/lib/saga -name <name> -admin -url https://saga.example.com"
fi
command -v docker >/dev/null && systemctl enable --now saga-runner.service || true
