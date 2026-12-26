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

	"github.com/thoreinstein/mealie-grocy-sync/internal/config"
	"github.com/thoreinstein/mealie-grocy-sync/internal/store"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	listener, err := net.Listen("tcp", ":8080")
	if err == nil {
		err = run(ctx, os.Getenv, listener)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "mealie-grocy-sync:", err)
		stop()
		os.Exit(1)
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

	var lastPoll atomic.Pointer[time.Time]
	server := &http.Server{Handler: newHandler(db, &lastPoll), ReadHeaderTimeout: 10 * time.Second}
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
	return errors.Join(server.Shutdown(shutdown), db.Close())
}
