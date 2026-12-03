#!/bin/sh
# check-update.sh — automatic update checker for Muse Bridge.
#
# Runs from cron every few hours (install.sh installs
# "0 */6 * * * <repo>/scripts/check-update.sh"). It checks
# whether the git remote has newer commits and, if so, updates
# this install in place: fast-forward pull, rebuild, restart.
#
# Safety rules:
#   - Only works on a git checkout. A tarball install (no .git)
#     exits quietly — nothing to update from.
#   - Never overwrites local changes: the pull is --ff-only, so
#     a diverged checkout is left alone (logged, exit 0).
#   - The new binary is built to a temp file first; the live
#     binary is only replaced after a successful build, and the
#     previous binary is kept as musebridge.prev.
#   - The runner service is restarted only if it is running
#     (try-restart); a stopped service stays stopped.
#   - Everything is logged to $DATA_DIR/update.log; failures
#     are logged, never fatal to cron (exit 0 unless the repo
#     dir itself is unusable).
#
# Env:
#   MUSE_BRIDGE_DATA — live data dir (default
#     ~/workspace/muse-bridge-data); the log goes there.
#   MUSE_BRIDGE_REPO — repo dir (default: this script's parent).

set -u
# Cron runs with a minimal PATH that usually lacks the Go
# toolchain (e.g. ~/.local/go/bin); add the usual locations
# so the rebuild below can find `go` even from cron.
PATH="$HOME/.local/go/bin:$HOME/go/bin:/usr/local/go/bin:$PATH"
export PATH
SCRIPT_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
REPO_DIR="${MUSE_BRIDGE_REPO:-$(dirname -- "$SCRIPT_DIR")}"
DATA_DIR="${MUSE_BRIDGE_DATA:-$HOME/workspace/muse-bridge-data}"
LOG="$DATA_DIR/update.log"

log() {
	mkdir -p "$DATA_DIR" 2>/dev/null || true
	printf '%s check-update: %s\n' "$(date -u +%FT%TZ 2>/dev/null || date +%FT%TZ)" "$*" >> "$LOG" 2>/dev/null || true
}

# Not a git checkout (e.g. tarball install): nothing to do.
if ! git -C "$REPO_DIR" rev-parse --git-dir >/dev/null 2>&1; then
	exit 0
fi

# Fetch quietly; no network (or no remote) is not an error.
if ! git -C "$REPO_DIR" fetch --quiet origin 2>/dev/null; then
	log "fetch failed (offline or no remote?) — will retry next run"
	exit 0
fi

# Upstream to track: the branch's upstream, else origin/HEAD,
# else origin/main, else origin/master.
UPSTREAM=$(git -C "$REPO_DIR" rev-parse --abbrev-ref --symbolic-full-name '@{u}' 2>/dev/null || true)
if [ -z "$UPSTREAM" ] || ! git -C "$REPO_DIR" rev-parse --verify --quiet "$UPSTREAM" >/dev/null 2>&1; then
	for cand in origin/HEAD origin/main origin/master; do
		if git -C "$REPO_DIR" rev-parse --verify --quiet "$cand" >/dev/null 2>&1; then
			UPSTREAM="$cand"
			break
		fi
	done
fi
if [ -z "${UPSTREAM:-}" ]; then
	log "no upstream branch found — skipping"
	exit 0
fi

LOCAL=$(git -C "$REPO_DIR" rev-parse HEAD 2>/dev/null || true)
REMOTE=$(git -C "$REPO_DIR" rev-parse "$UPSTREAM" 2>/dev/null || true)
if [ -z "$LOCAL" ] || [ -z "$REMOTE" ]; then
	log "could not resolve HEAD or $UPSTREAM — skipping"
	exit 0
fi
if [ "$LOCAL" = "$REMOTE" ]; then
	log "up to date ($LOCAL)"
	exit 0
fi
# Diverged (local commits on top): never overwrite local work.
if ! git -C "$REPO_DIR" merge-base --is-ancestor HEAD "$UPSTREAM" 2>/dev/null; then
	log "diverged from $UPSTREAM (local commits?) — not updating, resolve by hand"
	exit 0
fi

log "update available: $LOCAL -> $REMOTE ($UPSTREAM)"
if ! git -C "$REPO_DIR" merge --ff-only "$UPSTREAM" >/dev/null 2>&1; then
	log "fast-forward pull failed — leaving the old version in place"
	exit 0
fi

if ! command -v go >/dev/null 2>&1; then
	log "go toolchain not found — pulled but could not rebuild; restart the service by hand after building"
	exit 0
fi
if ! (cd "$REPO_DIR" && go build -o .musebridge.new . 2>>"$LOG"); then
	log "build failed — keeping the old binary"
	rm -f "$REPO_DIR/.musebridge.new"
	exit 0
fi
cp "$REPO_DIR/musebridge" "$REPO_DIR/musebridge.prev" 2>/dev/null || true
mv "$REPO_DIR/.musebridge.new" "$REPO_DIR/musebridge"
chmod +x "$REPO_DIR/musebridge" 2>/dev/null || true
log "rebuilt musebridge ($REMOTE)"

if command -v systemctl >/dev/null 2>&1; then
	if systemctl --user is-active --quiet muse-bridge.service 2>/dev/null; then
		if systemctl --user try-restart muse-bridge.service 2>>"$LOG"; then
			log "service restarted on the new build"
		else
			log "service restart failed — rebuild is in place, restart by hand"
		fi
	else
		log "service not running — new binary in place for the next start"
	fi
else
	log "no systemctl — new binary in place, restart the runner by hand"
fi
log "update done ($REMOTE)"
exit 0
