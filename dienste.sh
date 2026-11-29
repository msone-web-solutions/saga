#!/bin/sh
# Saga as launchd services of the logged-in user: server and runner start
# at login and are restarted when they crash.
#
#   ./dienste.sh install   create and start the services (creates missing tokens)
#   ./dienste.sh restart   after a new build (go build -o saga .)
#   ./dienste.sh status
#   ./dienste.sh remove    stop and delete the services (data stays)
# Old command names (installieren, neustart, entfernen) still work.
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
	# bootout returns before the service is really gone – right after it,
	# bootstrap fails with "Input/output error". Wait briefly and retry.
	for versuch in 1 2 3 4 5; do
		sleep 1
		launchctl bootstrap "$DOMAIN" "$AGENTS/$1.plist" 2>/dev/null && return 0
	done
	launchctl bootstrap "$DOMAIN" "$AGENTS/$1.plist"
}

cmd=${1:-status}
case "$cmd" in
installieren) cmd=install ;;
neustart) cmd=restart ;;
entfernen) cmd=remove ;;
esac
[ "$cmd" = "${1:-status}" ] || echo "dienste.sh: \"$1\" is deprecated, use \"$cmd\"" >&2

case "$cmd" in
install)
	[ -x "$ORDNER/saga" ] || { echo "build first: go build -o saga ." >&2; exit 1; }
	mkdir -p "$AGENTS" "$LOGS"
	mkdir -p "$KONFIG" && chmod 700 "$KONFIG"
	# Runner token (role runner) and personal token (write) – only if there is none yet.
	[ -s "$KONFIG/runner.token" ] || "$ORDNER/saga" token new -data "$ORDNER/data" -name runner-mac -roles runner -file "$KONFIG/runner.token"
	[ -s "$KONFIG/token" ] || "$ORDNER/saga" token new -data "$ORDNER/data" -name marcel -roles write -machine -file "$KONFIG/token"
	# Local only (127.0.0.1), every request needs a token.
	plist cloud.msone.saga.server server -addr 127.0.0.1:7420 -data "$ORDNER/data" -hosts saga.test -create-repos all
	plist cloud.msone.saga.runner runner -server http://127.0.0.1:7420 -name mac -slots 6 -warm 4 -work "$ORDNER/data/runner" -token-file "$KONFIG/runner.token"
	laden cloud.msone.saga.server
	laden cloud.msone.saga.runner
	echo "Saga is running as a service. Logs: $LOGS"
	;;
restart)
	launchctl kickstart -k "$DOMAIN/cloud.msone.saga.server"
	launchctl kickstart -k "$DOMAIN/cloud.msone.saga.runner"
	;;
remove)
	for l in cloud.msone.saga.runner cloud.msone.saga.server; do
		launchctl bootout "$DOMAIN/$l" 2>/dev/null || true
		rm -f "$AGENTS/$l.plist"
	done
	echo "Services removed, data in $ORDNER/data stays."
	;;
status)
	for l in cloud.msone.saga.server cloud.msone.saga.runner; do
		if launchctl print "$DOMAIN/$l" >/dev/null 2>&1; then
			launchctl print "$DOMAIN/$l" | awk -v l="$l" '/^\tstate =/{s=$3} /^\tpid =/{p=$3} END{printf "%s: %s%s\n", l, s, (p ? " (pid " p ")" : "")}'
		else
			echo "$l: not installed"
		fi
	done
	;;
*)
	echo "usage: $0 install|restart|status|remove" >&2
	exit 2
	;;
esac
