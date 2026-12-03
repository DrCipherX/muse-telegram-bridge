#!/bin/sh
# Muse Bridge installer — self-hosted, single-owner.
# Builds the Go runner, creates the live data dir skeleton and
# installs the systemd user unit. Idempotent: safe to re-run.
# Never writes your token: you put it in token.txt yourself.
set -eu

REPO_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
BIN_DIR="$REPO_DIR"
DATA_DIR="${MUSE_BRIDGE_DATA:-$HOME/workspace/muse-bridge-data}"
UNIT_DIR="$HOME/.config/systemd/user"

echo "== Muse Bridge installer =="
echo "repo: $REPO_DIR"
echo "data: $DATA_DIR"

# 1. Go toolchain.
if ! command -v go >/dev/null 2>&1; then
	echo "error: 'go' not found — install Go 1.24+ first (https://go.dev/dl/)" >&2
	exit 1
fi
echo "go: $(go version)"

# 2. Build.
echo "-- building musebridge..."
cd "$REPO_DIR"
go build -o musebridge .
echo "built: $BIN_DIR/musebridge"

# 3. Live data dir skeleton (user data — never in git).
echo "-- creating data dir..."
mkdir -p "$DATA_DIR/inbox" "$DATA_DIR/outbox" "$DATA_DIR/sent" "$DATA_DIR/failed" "$DATA_DIR/backup" "$DATA_DIR/files"
if [ ! -f "$DATA_DIR/token.txt" ]; then
	: > "$DATA_DIR/token.txt"
	chmod 600 "$DATA_DIR/token.txt"
	echo "created empty $DATA_DIR/token.txt (0600) — put your BotFather token in it"
else
	chmod 600 "$DATA_DIR/token.txt"
fi
if [ ! -f "$DATA_DIR/pairing_code.txt" ]; then
	# 4 random bytes, hex — same format the runner rotates to after bind.
	if command -v openssl >/dev/null 2>&1; then
		openssl rand -hex 4 > "$DATA_DIR/pairing_code.txt"
	else
		head -c 4 /dev/urandom | od -An -tx1 | tr -d ' \n' > "$DATA_DIR/pairing_code.txt"
		echo >> "$DATA_DIR/pairing_code.txt"
	fi
	chmod 600 "$DATA_DIR/pairing_code.txt"
	echo "pairing code created (0600) — see it with: cat $DATA_DIR/pairing_code.txt"
fi
if [ ! -f "$DATA_DIR/state.json" ]; then
	# Fresh install: English by default (lang package: FreshInstall).
	# The owner can switch anytime with /lang inside the bot.
	echo '{"lang": "en"}' > "$DATA_DIR/state.json"
fi

# 4. systemd user unit (uses %h = your home, works unedited).
echo "-- installing systemd user unit..."
mkdir -p "$UNIT_DIR"
# The unit points at this repo + the data dir; rewrite %h paths only
# if the repo is not under $HOME/workspace/muse-bridge.
if [ "$REPO_DIR" = "$HOME/workspace/muse-bridge" ] && [ "$DATA_DIR" = "$HOME/workspace/muse-bridge-data" ]; then
	cp "$REPO_DIR/muse-bridge.service" "$UNIT_DIR/muse-bridge.service"
else
	sed -e "s|%h/workspace/muse-bridge|$REPO_DIR|g" \
	    -e "s|%h/workspace/muse-bridge-data|$DATA_DIR|g" \
	    "$REPO_DIR/muse-bridge.service" > "$UNIT_DIR/muse-bridge.service"
fi

if command -v systemctl >/dev/null 2>&1; then
	systemctl --user daemon-reload || true
fi

# 5. Automatic update check (every 6h, scripts/check-update.sh).
# install.sh runs on a git checkout, so the checker can pull new
# versions; a tarball install has no .git and the script exits
# quietly. Skip with MUSE_BRIDGE_NO_AUTO_UPDATE=1.
if [ -z "${MUSE_BRIDGE_NO_AUTO_UPDATE:-}" ]; then
	if command -v crontab >/dev/null 2>&1; then
		CRON_LINE="0 */6 * * * $REPO_DIR/scripts/check-update.sh >> $DATA_DIR/update.log 2>&1"
		if ! crontab -l 2>/dev/null | grep -Fq "scripts/check-update.sh"; then
			(crontab -l 2>/dev/null; echo "$CRON_LINE") | crontab -
			echo "auto-update cron installed (every 6h) — log: $DATA_DIR/update.log"
			echo "  (skip with MUSE_BRIDGE_NO_AUTO_UPDATE=1, remove with crontab -e)"
		fi
	fi
fi

echo ""
echo "Done. Next steps:"
echo "  1. Put your BotFather token in: $DATA_DIR/token.txt"
echo "  2. systemctl --user enable --now muse-bridge.service"
echo "  3. In Telegram, send to your bot:  /start \$(cat $DATA_DIR/pairing_code.txt)"
echo "  4. /menu — the 6-category menu should appear."
echo "  Language is English by default; switch with /lang (or the menu button)."
echo ""
echo "Worker side: the runner only moves messages; a Muse host must"
echo "run turns over inbox/ -> outbox/. See docs/WORKER-PROTOCOL.md."
