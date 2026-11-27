#!/bin/sh
# Saga als launchd-Dienste des angemeldeten Nutzers: Server und Runner starten
# mit der Anmeldung und werden neu gestartet, wenn sie abstürzen.
#
#   ./dienste.sh installieren   Dienste anlegen und starten (legt fehlende Tokens an)
#   ./dienste.sh neustart       nach einem neuen Build (go build -o saga .)
#   ./dienste.sh status
#   ./dienste.sh entfernen      Dienste stoppen und löschen (Daten bleiben)
set -eu

ORDNER=$(cd "$(dirname "$0")" && pwd)
AGENTS="$HOME/Library/LaunchAgents"
LOGS="$HOME/Library/Logs/saga"
DOMAIN="gui/$(id -u)"
KONFIG="$HOME/.config/saga"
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
	# bootout kehrt zurück, bevor der Dienst wirklich weg ist – direkt danach
	# scheitert bootstrap mit „Input/output error“. Kurz warten und wiederholen.
	for versuch in 1 2 3 4 5; do
		sleep 1
		launchctl bootstrap "$DOMAIN" "$AGENTS/$1.plist" 2>/dev/null && return 0
	done
	launchctl bootstrap "$DOMAIN" "$AGENTS/$1.plist"
}

case "${1:-status}" in
installieren)
	[ -x "$ORDNER/saga" ] || { echo "Erst bauen: go build -o saga ." >&2; exit 1; }
	mkdir -p "$AGENTS" "$LOGS"
	mkdir -p "$KONFIG" && chmod 700 "$KONFIG"
	# Runner-Token (Rolle runner) und persönliches Token (schreiben) – nur wenn noch keins da ist.
	[ -s "$KONFIG/runner.token" ] || "$ORDNER/saga" token neu -data "$ORDNER/data" -name runner-mac -rollen runner -datei "$KONFIG/runner.token"
	[ -s "$KONFIG/token" ] || "$ORDNER/saga" token neu -data "$ORDNER/data" -name marcel -rollen schreiben -maschine -datei "$KONFIG/token"
	# Nur lokal (127.0.0.1), jeder Zugriff braucht ein Token.
	plist cloud.msone.saga.server server -addr 127.0.0.1:7420 -data "$ORDNER/data" -hosts saga.test -repo-anlegen alle
	plist cloud.msone.saga.runner runner -server http://127.0.0.1:7420 -name mac -slots 6 -warm 4 -work "$ORDNER/data/runner" -token-datei "$KONFIG/runner.token"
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
