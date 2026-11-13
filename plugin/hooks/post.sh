#!/usr/bin/env bash
# Forwards one hook event to hq and prints the reply. With "wake", a reply wakes the idle session.
# A headless run has nobody to wake and would wait on the idle hook for its full timeout, so it is left alone.
[ "${CLAUDE_CODE_SESSION_ATTENDED:-1}" = 0 ] && exit 0
# The address and token come from files only this user can write. The reply decides permissions,
# so neither may come from the environment, which a project's settings can set.
url=$(cat "$HOME/.hq/url" 2>/dev/null) || exit 0
# -f keeps an error page from being mistaken for a reply, which would wake the session in a loop.
# -q and --noproxy keep a curlrc or a proxy variable from sending the token, and the decision, through somewhere else.
reply=$(curl -q -sf --noproxy '*' --connect-timeout 2 --max-time 86400 \
  -H "Authorization: Bearer $(cat "$HOME/.hq/token" 2>/dev/null)" \
  --data-binary @- "$url/hook")
if [ "$1" = wake ] && [ -n "$reply" ]; then
  printf '%s\n' "$reply" >&2
  exit 2
fi
printf '%s' "$reply"
