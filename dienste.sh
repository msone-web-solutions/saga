#!/bin/sh
# Saga als launchd-Dienste des angemeldeten Nutzers: Server und Runner starten
# mit der Anmeldung und werden neu gestartet, wenn sie abstürzen.
#
#   ./dienste.sh installieren   Dienste anlegen und starten
#   ./dienste.sh neustart       nach einem neuen Build (go build -o saga .)
#   ./dienste.sh status
#   ./dienste.sh entfernen      Dienste stoppen und löschen (Daten bleiben)
set -eu

ORDNER=$(cd "$(dirname "$0")" && pwd)
AGENTS="$HOME/Library/LaunchAgents"
LOGS="$HOME/Library/Logs/saga"
DOMAIN="gui/$(id -u)"
PFAD="$HOME/.docker/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin"

plist() { # label, argumente...
	label=$1
	shift
	{
		cat <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key><string>$label</string>
	<key>ProgramArguments</key>
	<array>
		<string>$ORDNER/saga</string>
EOF
		for a in "$@"; do
			printf '\t\t<string>%s</string>\n' "$a"
		done
		cat <<EOF
	</array>
	<key>WorkingDirectory</key><string>$ORDNER</string>
	<key>EnvironmentVariables</key>
	<dict><key>PATH</key><string>$PFAD</string></dict>
	<key>RunAtLoad</key><true/>
	<key>KeepAlive</key><true/>
	<key>ThrottleInterval</key><integer>5</integer>
	<key>ProcessType</key><string>Interactive</string>
	<key>StandardOutPath</key><string>$LOGS/${label##*.}.log</string>
	<key>StandardErrorPath</key><string>$LOGS/${label##*.}.log</string>
</dict>
</plist>
EOF
	} > "$AGENTS/$label.plist"
}

laden() {
	launchctl bootout "$DOMAIN/$1" 2>/dev/null || true
	launchctl bootstrap "$DOMAIN" "$AGENTS/$1.plist"
}

case "${1:-status}" in
installieren)
	[ -x "$ORDNER/saga" ] || { echo "Erst bauen: go build -o saga ." >&2; exit 1; }
	mkdir -p "$AGENTS" "$LOGS"
	# Nur lokal (127.0.0.1) – der POC hat keine Anmeldung.
	plist cloud.msone.saga.server server -addr 127.0.0.1:7420 -data "$ORDNER/data"
	plist cloud.msone.saga.runner runner -server http://127.0.0.1:7420 -name mac -slots 6 -warm 2 -work "$ORDNER/data/runner"
	laden cloud.msone.saga.server
	laden cloud.msone.saga.runner
	echo "Saga läuft als Dienst. Logs: $LOGS"
	;;
neustart)
	launchctl kickstart -k "$DOMAIN/cloud.msone.saga.server"
	launchctl kickstart -k "$DOMAIN/cloud.msone.saga.runner"
	;;
entfernen)
	for l in cloud.msone.saga.runner cloud.msone.saga.server; do
		launchctl bootout "$DOMAIN/$l" 2>/dev/null || true
		rm -f "$AGENTS/$l.plist"
	done
	echo "Dienste entfernt, Daten in $ORDNER/data bleiben."
	;;
status)
	for l in cloud.msone.saga.server cloud.msone.saga.runner; do
		if launchctl print "$DOMAIN/$l" >/dev/null 2>&1; then
			launchctl print "$DOMAIN/$l" | awk -v l="$l" '/^\tstate =/{s=$3} /^\tpid =/{p=$3} END{printf "%s: %s%s\n", l, s, (p ? " (pid " p ")" : "")}'
		else
			echo "$l: nicht eingerichtet"
		fi
	done
	;;
*)
	echo "Aufruf: $0 installieren|neustart|status|entfernen" >&2
	exit 2
	;;
esac
