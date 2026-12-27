// Command mealie-grocy-sync deducts the ingredients of cooked Mealie recipes
// from Grocy stock.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/thoreinstein/mealie-grocy-sync/internal/api"
	"github.com/thoreinstein/mealie-grocy-sync/internal/config"
	"github.com/thoreinstein/mealie-grocy-sync/internal/deduct"
	"github.com/thoreinstein/mealie-grocy-sync/internal/poll"
	"github.com/thoreinstein/mealie-grocy-sync/internal/store"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := command(ctx, os.Args[1:], os.Getenv); err != nil {
		fmt.Fprintln(os.Stderr, "mealie-grocy-sync:", err)
		stop()
		os.Exit(1)
	}
}

// command runs the service, or the subcommand in args.
func command(ctx context.Context, args []string, getenv func(string) string) error {
	switch {
	case len(args) == 0:
		listener, err := net.Listen("tcp", ":8080")
		if err != nil {
			return err
		}
		return run(ctx, getenv, listener)
	case len(args) == 1 && args[0] == "seed-foods":
		return seedFoods(ctx, getenv, os.Stdout)
	default:
		return errors.New("usage: mealie-grocy-sync [seed-foods]")
	}
}

// run serves on listener until ctx is done.
func run(ctx context.Context, getenv func(string) string, listener net.Listener) error {
	defer listener.Close()
	c, err := config.Load(getenv)
	if err != nil {
		return err
	}
	db, err := store.Open(ctx, c.DBPath)
	if err != nil {
		return err
	}
	defer db.Close()

	deductor := &deduct.Deductor{
		DB: db, MealieURL: c.MealieURL, MealieToken: c.MealieToken,
		GrocyURL: c.GrocyURL, GrocyAPIKey: c.GrocyAPIKey, DryRun: c.DryRun,
	}
	poller := &poll.Poller{
		DB: db, MealieURL: c.MealieURL, MealieToken: c.MealieToken,
		Location: c.Location, StartAfter: c.StartAfter, Deduct: deductor.Deduct,
	}
	if err := poller.CheckStart(ctx); err != nil {
		return err
	}

	var lastPoll atomic.Pointer[time.Time]
	pollCtx, stopPolling := context.WithCancel(ctx)
	polling := make(chan struct{})
	go func() {
		defer close(polling)
		pollEvery(pollCtx, c.PollInterval, poller, &lastPoll)
	}()
	// The database closes only after the poll in progress has stopped.
	defer func() { stopPolling(); <-polling }()
	handler := newHandler(db, &lastPoll)
	api.Add(handler, deductor)
	server := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	failed := make(chan error, 1)
	go func() { failed <- server.Serve(listener) }()
	slog.Info("started", "address", listener.Addr().String(), "dry_run", c.DryRun, "poll_interval", c.PollInterval, "time_zone", c.Location.String())

	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	err = server.Shutdown(shutdown)
	<-polling
	return errors.Join(err, db.Close())
}

// pollEvery polls now and then once per interval until ctx is done. A failed
// poll is logged and tried again at the next one.
func pollEvery(ctx context.Context, interval time.Duration, poller *poll.Poller, lastPoll *atomic.Pointer[time.Time]) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		if err := poller.Poll(ctx); err == nil {
			now := time.Now()
			lastPoll.Store(&now)
		} else if ctx.Err() == nil {
			slog.Error("poll", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
