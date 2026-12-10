#!/usr/bin/env bash
# Prints one rongo thread as JSON: its messages, their feedback and the server
# log lines of its turns, read from that instance's GET /api/logs/threads/{id}.
#
# Usage: RONGO_URL=<origin> scripts/thread.sh <thread-url>
#
#   RONGO_URL=https://rongo.example.com scripts/thread.sh https://rongo.example.com/thread/Ab3_x-9
#
# RONGO_URL is your own instance's origin (scheme, host, port; no path). The
# thread URL must carry exactly that origin, else the token is not sent: a
# pasted link to some other host never gets it. http is accepted only for
# localhost, 127.0.0.1 and [::1].
#
# RONGO_LOG_TOKEN holds the instance's BACKEND_LOG_TOKEN. The token goes to
# curl on stdin, never on the command line, so it does not show in ps.
set -euo pipefail

usage="usage: RONGO_URL=<origin> scripts/thread.sh <thread-url>"

if [ "$#" -ne 1 ]; then
	echo "$usage" >&2
	exit 2
fi

if [ -z "${RONGO_URL:-}" ]; then
	echo "thread.sh: RONGO_URL is unset or empty; it holds your instance's origin, e.g. https://rongo.example.com" >&2
	exit 2
fi

if [ -z "${RONGO_LOG_TOKEN:-}" ]; then
	echo "thread.sh: RONGO_LOG_TOKEN is unset or empty; it holds the instance's BACKEND_LOG_TOKEN" >&2
	exit 2
fi

lower() {
	printf '%s' "$1" | tr '[:upper:]' '[:lower:]'
}

# Scheme and host compare case-insensitively; the id after them does not.
origin_re='^(https?)://([^/?#@]+)$'
want=$(lower "${RONGO_URL%/}")
if ! [[ $want =~ $origin_re ]]; then
	echo "thread.sh: RONGO_URL is not an origin (want http(s)://<host>[:<port>], no path): $RONGO_URL" >&2
	exit 2
fi

thread_url_re='^([A-Za-z][A-Za-z0-9+.-]*://[^/?#@]+)/thread/([A-Za-z0-9_-]+)/?([?#].*)?$'
if ! [[ $1 =~ $thread_url_re ]]; then
	echo "thread.sh: not a thread URL (want http(s)://<host>/thread/<id>): $1" >&2
	exit 2
fi
origin=$(lower "${BASH_REMATCH[1]}")
id=${BASH_REMATCH[2]}

if [ "$origin" != "$want" ]; then
	echo "thread.sh: the thread URL's origin $origin is not RONGO_URL's $want; the token is not sent" >&2
	exit 2
fi

[[ $origin =~ $origin_re ]]
scheme=${BASH_REMATCH[1]}
authority=${BASH_REMATCH[2]}
if [ "$scheme" = http ]; then
	case $authority in
	\[*) host=${authority%%]*}] ;;
	*) host=${authority%%:*} ;;
	esac
	case $host in
	localhost | 127.0.0.1 | '[::1]') ;;
	*)
		echo "thread.sh: http only for localhost, 127.0.0.1 or [::1], not $host; the token is not sent in clear" >&2
		exit 2
		;;
	esac
fi

status=0
curl -fsS -H @- "$origin/api/logs/threads/$id" <<<"Authorization: Bearer $RONGO_LOG_TOKEN" || status=$?
if [ "$status" -eq 22 ]; then
	echo "thread.sh: HTTP error: 401 = RONGO_LOG_TOKEN does not match the instance's BACKEND_LOG_TOKEN (or it has none), 404 = no such thread or the instance predates the route" >&2
fi
exit "$status"
