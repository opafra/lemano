#!/bin/sh
# Posts Lemano's summary to a chat webhook when a target needs attention,
# and posts nothing otherwise. The webhook URL is read from a curl config
# file (one line: url = "https://..."), readable by this account only, so
# that it never appears on a command line, where other users of the
# machine could see it.
set -eu

config=${LEMANO_WEBHOOK_CONFIG:-/etc/lemano/webhook.curl}

status=0
summary=$(lemano summary -o json --detailed-exitcode) || status=$?
case $status in
0) exit 0 ;;   # nothing needs attention
8) ;;          # at least one target needs attention
*) exit "$status" ;;
esac

printf '%s\n' "$summary" | jq '{text: ([.headline] + [.targets[]
    | select(.state != "unchanged")
    | "\(.name): \(.state)" + (if .actions then " (" + (.actions | join("; ")) + ")" else "" end)]
  | join("\n"))}' |
  curl --silent --show-error --fail --config "$config" \
    --header 'Content-Type: application/json' --data-binary @-
