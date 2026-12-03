#!/bin/sh
# poll-worker.sh — reference generic worker-host poller for Muse Bridge.
#
# The runner (musebridge run) only moves messages: Telegram -> inbox/,
# outbox/ -> Telegram. Answering is a separate worker's job. This script is
# the smallest possible host for that worker: it watches inbox/ every few
# seconds, claims each new record, and runs YOUR worker command on it.
#
# Usage:
#   LIVE_DIR=~/workspace/muse-bridge-data \
#   WORKER_CMD="muse --print --file" \
#   ./scripts/poll-worker.sh
#
#   - LIVE_DIR: the live dir the runner uses (default ~/workspace/muse-bridge-data)
#   - POLL_INTERVAL: seconds between scans (default 5)
#   - WORKER_CMD: command run per claimed record; the claimed file path is
#     appended as its last argument. It must read the record, do the work,
#     write outbox/reply-<update_id>.json, append the transcript, and delete
#     the claimed file when done. If WORKER_CMD is unset, this script only
#     claims and reports — it never answers on its own.
#
# Claim rules (see docs/WORKER-PROTOCOL.md): never mv over an existing
# claimed file; write progress-<update_id>.json in the same step as the mv;
# skip records whose reply already exists in sent/ or outbox/ (stale wake).
# Only one instance may run: flock on $LIVE_DIR/.poll-worker.lock.

set -u
LIVE_DIR="${LIVE_DIR:-$HOME/workspace/muse-bridge-data}"
POLL_INTERVAL="${POLL_INTERVAL:-5}"
INBOX="$LIVE_DIR/inbox"
OUTBOX="$LIVE_DIR/outbox"
SENT="$LIVE_DIR/sent"

mkdir -p "$INBOX" "$OUTBOX" "$SENT"
exec 9>"$LIVE_DIR/.poll-worker.lock"
if ! flock -n 9; then
  echo "poll-worker: another instance is running, exiting" >&2
  exit 1
fi
echo "poll-worker: watching $INBOX every ${POLL_INTERVAL}s (worker: ${WORKER_CMD:-<none — claim only>})"

while true; do
  for f in "$INBOX"/msg-*.json; do
    [ -e "$f" ] || continue
    base=$(basename "$f")
    id=${base#msg-}; id=${id%.json}
    claimed="$INBOX/claimed-$base"
    # Stale wake: already answered.
    [ -e "$SENT/reply-$id.json" ] || [ -e "$OUTBOX/reply-$id.json" ] && continue
    # Already claimed by another worker.
    [ -e "$claimed" ] && continue
    if ! mv "$f" "$claimed" 2>/dev/null; then
      continue # lost the race; another worker has it
    fi
    now=$(date +%s)
    tmp="$LIVE_DIR/.progress-$id.tmp.$$"
    printf '{"text":"worker started","steps":[{"t":"working","s":"doing"}],"started":%s,"ts":%s,"update_id":%s}' \
      "$now" "$now" "$id" > "$tmp" && mv "$tmp" "$LIVE_DIR/progress-$id.json"
    echo "poll-worker: claimed $id"
    if [ -n "${WORKER_CMD:-}" ]; then
      # Run in background so one slow turn never blocks the next claim.
      # The worker owns the claimed file from here on.
      $WORKER_CMD "$claimed" &
    else
      echo "poll-worker: WORKER_CMD unset — leaving $id claimed (set WORKER_CMD to answer)" >&2
    fi
  done
  sleep "$POLL_INTERVAL"
done
