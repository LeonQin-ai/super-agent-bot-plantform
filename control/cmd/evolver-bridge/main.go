package main

import (
	"context"
	"flag"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/LeonQin-ai/super-agent-bot-plantform/control/internal/evolverbridge"
)

func main() {
	var cfg evolverbridge.Config
	flag.StringVar(&cfg.PlatformDB, "platform-db", os.Getenv("LIGHT_AGENT_DB_PATH"), "absolute path to platform SQLite database")
	flag.StringVar(&cfg.Checkpoint, "checkpoint", "", "absolute path to a separate SQLite checkpoint database")
	flag.StringVar(&cfg.Tenant, "tenant", "", "exact platform tenant ID to forward")
	flag.StringVar(&cfg.Source, "source", "", "stable name of this platform installation")
	flag.StringVar(&cfg.EvolverURL, "evolver", "", "dedicated Evolver HTTPS or loopback HTTP origin")
	interval := flag.Duration("interval", 30*time.Second, "poll interval when the source is idle or delivery fails")
	once := flag.Bool("once", false, "forward a single bounded batch and exit")
	flag.Parse()
	if *interval < 5*time.Second || flag.NArg() != 0 {
		slog.Error("invalid bridge arguments")
		os.Exit(2)
	}
	cfg.IDKey = os.Getenv("EVOLVER_BRIDGE_ID_KEY")
	cfg.Token = os.Getenv("EVOLVER_BRIDGE_TOKEN")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	bridge, err := evolverbridge.Open(ctx, cfg)
	if err != nil {
		slog.Error("open Evolver telemetry bridge", "error", err)
		os.Exit(1)
	}
	if *once {
		count, pollErr := bridge.Poll(ctx)
		closeErr := bridge.Close()
		slog.Info("Evolver telemetry delivered", "count", count)
		if pollErr != nil || closeErr != nil {
			slog.Error("Evolver telemetry poll failed", "error", pollErr, "close_error", closeErr)
			os.Exit(1)
		}
		return
	}
	defer bridge.Close()
	for ctx.Err() == nil {
		count, err := bridge.Poll(ctx)
		if ctx.Err() != nil {
			return
		}
		if count != 0 {
			slog.Info("Evolver telemetry delivered", "count", count)
		}
		if err != nil {
			slog.Warn("Evolver telemetry will retry", "error", err)
		} else if count != 0 {
			continue
		}
		timer := time.NewTimer(*interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}
