// Command musebridge is the Go rewrite of Muse Bridge (Telegram bridge),
// built incrementally with parity tests against the live Python bridge.
// The Python bridge stays live until the final cutover step.
//
// Safety rules for this codebase:
//   - Never print or embed the bot token. The token is only read from
//     ~/workspace/telegram-bridge/token.txt when actually calling the
//     Telegram API, and only its existence is ever reported.
//   - Never write to the Python bridge's inbox/outbox/state files except
//     through the same file protocol the Python bridge uses, and only
//     after the shadow-mode parity step has passed.
//
// Subcommands:
//
//	musebridge run --live-dir <dir>
//	  The live runner: long-poll Telegram, dispatch through the
//	  engine, flush the outbox. Refuses to start while the Python
//	  bridge service is active (two pollers race on one token);
//	  there is no override flag — stop the Python service first.
//	  This is the cutover process; it does NOT switch traffic by
//	  itself — the Python service must be stopped first, and
//	  rollback is starting it again.
//
//	musebridge shadow --live-dir <dir> [--root <dir>] [--limit N]
//		[--passes N] [--interval-secs S]
//	  One bounded shadow pass (default): snapshot the live bridge
//	  read-only, route + answer its unclaimed inbox records with
//	  the Go engine, and compare against Python's sent/ replies
//	  in a later pass. Never polls Telegram, never sends, never
//	  writes to live files. --passes N runs N bounded passes.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"musebridge/gateway"
	"musebridge/runner"
	"musebridge/shadow"
)

const version = "0.6.41-runner"

func main() {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "shadow":
			runShadow(os.Args[2:])
			return
		case "run":
			runLive(os.Args[2:])
			return
		case "wake-decision":
			// v0.6.36 (msg 570038921): the hook's wake-decision used
			// to run through Python gateway.py on every 5s poll —
			// the last Python in the live wake path. The Go
			// gateway already had a parity WakeDecision; this
			// subcommand just exposes it with the same JSON shape
			// ({"messages": [...]}) so the hook can call Go.
			runWakeDecision(os.Args[2:])
			return
		default:
			// An unknown subcommand used to fall through to the
			// health check silently; fail loudly instead.
			if !strings.HasPrefix(os.Args[1], "-") {
				fmt.Fprintf(os.Stderr, "musebridge: unknown subcommand %q (want run or shadow)\n", os.Args[1])
				os.Exit(2)
			}
		}
	}

	bridgeDir := flag.String("live-dir", "", "path to the live bridge directory (read-only checks only)")
	flag.Parse()

	fmt.Printf("musebridge %s (go %s)\n", version, runtime.Version())
	if *bridgeDir == "" {
		fmt.Println("live-dir not set; nothing to do yet.")
		fmt.Println("usage: musebridge run --live-dir ~/workspace/telegram-bridge")
		fmt.Println("       musebridge shadow --live-dir ~/workspace/telegram-bridge")
		return
	}
	// Read-only health check: report existence only, never content.
	// Only files the Go runner itself needs: state.json, token.txt.
	// (tasks.json is created lazily and used to be reported missing
	// misleadingly; bot.py/gateway.py are Python-era files.)
	for _, name := range []string{"state.json", "token.txt"} {
		p := filepath.Join(*bridgeDir, name)
		if _, err := os.Stat(p); err == nil {
			fmt.Printf("present: %s\n", name)
		} else {
			fmt.Printf("missing: %s\n", name)
		}
	}
}

// runLive starts the live runner: long-poll, dispatch, flush.
// SIGINT/SIGTERM shut it down gracefully; the systemd unit uses
// Restart=always, so a crash restarts it like the Python bot.
// --dry-run validates the dir + token and exits without polling.
func runLive(args []string) {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	home, _ := os.UserHomeDir()
	bridgeDir := fs.String("live-dir", filepath.Join(home, "workspace", "telegram-bridge"), "bridge directory (inbox/outbox/state/token)")
	dryRun := fs.Bool("dry-run", false, "validate config and exit without polling or sending")
	_ = fs.Parse(args)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	r := runner.New(runner.Config{
		LiveDir: *bridgeDir,
		DryRun:  *dryRun,
		Log:     func(format string, args ...any) { fmt.Printf(format+"\n", args...) },
	})
	if err := r.Run(ctx); err != nil {
		fmt.Fprintf(os.Stderr, "run: %v\n", err)
		os.Exit(1)
	}
}

// runWakeDecision prints one wake-decision payload as JSON:
// {"messages": [{"file": ..., "chat_id": ..., "from": ..., "session": ...}]}.
// Same semantics as the old Python gateway.py wake-decision: stale
// claims are recovered, wakeable messages are returned (max --max,
// default 5), bursts coalesce (2s settle, 15s cap), and the
// wake-state file is updated. Empty inbox prints {"messages":[]}.
func runWakeDecision(args []string) {
	fs := flag.NewFlagSet("wake-decision", flag.ExitOnError)
	home, _ := os.UserHomeDir()
	bridgeDir := fs.String("live-dir", filepath.Join(home, "workspace", "telegram-bridge"), "bridge directory (inbox/gateway/wake-state.json)")
	maxN := fs.Int("max", 5, "max messages per pass")
	_ = fs.Parse(args)

	payload := gateway.WakeDecision(*bridgeDir, &gateway.WakeConfig{MaxN: *maxN})
	b, err := json.Marshal(payload)
	if err != nil {
		fmt.Fprintf(os.Stderr, "wake-decision: %v\n", err)
		os.Exit(1)
	}
	fmt.Println(string(b))
}

// runShadow runs one (or --passes N bounded) shadow pass(es).
func runShadow(args []string) {
	fs := flag.NewFlagSet("shadow", flag.ExitOnError)
	home, _ := os.UserHomeDir()
	liveDir := fs.String("live-dir", filepath.Join(home, "workspace", "telegram-bridge"), "live Python bridge directory (read-only)")
	root := fs.String("root", filepath.Join(home, "workspace", "muse-bridge-go", "shadow"), "shadow root for run directories")
	runID := fs.String("run-id", "", "run directory name (default: time-based)")
	limit := fs.Int("limit", 0, "max inbox records per pass (0 = all)")
	passes := fs.Int("passes", 1, "bounded number of passes (1 = single pass)")
	interval := fs.Int("interval-secs", 60, "sleep between passes")
	_ = fs.Parse(args)

	if *passes < 1 {
		*passes = 1
	}
	opts := shadow.Options{
		LiveDir: *liveDir,
		Root:    *root,
		RunID:   *runID,
		Limit:   *limit,
		Logf:    func(format string, args ...any) { fmt.Printf(format+"\n", args...) },
	}
	sums, err := shadow.RunWatch(opts, *passes, time.Duration(*interval)*time.Second)
	if err != nil {
		fmt.Fprintf(os.Stderr, "shadow: %v\n", err)
		os.Exit(1)
	}
	for _, s := range sums {
		fmt.Printf("shadow: run %s done: records=%d matched=%d mismatched=%d deferred=%d awaiting=%d go-answered-python-silent=%d go-skipped-python-answered=%d unparsable=%d\n  logs: %s\n",
			s.RunID, s.Records, s.Matched, s.Mismatched, s.Deferred, s.Awaiting,
			s.GoAnsweredPythonSilent, s.GoSkippedPythonAnswered, s.Unparsable, s.RunDir)
	}
}
