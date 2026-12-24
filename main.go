// Command scoreboard serves live scoreboards: one control link changes the
// score, and every page that shows the board updates.
//
//	PORT     listen port (default 8080)
//	DB_PATH  SQLite database file (default scoreboard.db)
//	CLIENT_IP_HEADER  header in which the host's proxy puts the visitor's
//	         address, such as Fly-Client-IP; used to limit new boards
//	--dev    enable livetemplate's dev mode, which accepts any WebSocket origin
//
// The --version flag prints the version, and --healthcheck asks a running
// server whether it is healthy.
//
// Without --dev, the allowed origins and the other LVT_* settings come from
// the environment. Set LVT_TRUST_FORWARDED_HEADERS=false when no reverse
// proxy stands in front of the server.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/livetemplate/livetemplate"
)

// version is set when a release is built.
var version = "dev"

func main() {
	dev := flag.Bool("dev", false, "enable dev mode (accepts any WebSocket origin)")
	showVersion := flag.Bool("version", false, "print the version and exit")
	healthcheck := flag.Bool("healthcheck", false, "ask the server on PORT whether it is healthy, and exit 0 if it is")
	flag.Parse()
	if *showVersion {
		fmt.Println(version)
		return
	}
	if *healthcheck {
		os.Exit(checkHealth("http://localhost:" + envOr("PORT", "8080") + "/healthz"))
	}

	env, err := livetemplate.LoadEnvConfig()
	if err != nil {
		log.Fatalf("load configuration: %v", err)
	}
	if err := env.Validate(); err != nil {
		log.Fatalf("invalid configuration: %v", err)
	}
	opts := env.ToOptions()
	if *dev {
		opts = append(opts, livetemplate.WithDevMode(true))
	}

	store, err := OpenStore(envOr("DB_PATH", "scoreboard.db"))
	if err != nil {
		log.Fatalf("open database: %v", err)
	}
	defer func() { _ = store.Close() }()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go deleteExpiredBoards(ctx, store)

	server := &http.Server{
		Addr: ":" + envOr("PORT", "8080"),
		Handler: Handler(store, Config{
			TrustForwardedHeaders: env.TrustForwardedHeaders,
			ClientIPHeader:        os.Getenv("CLIENT_IP_HEADER"),
		}, opts...),
	}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()
	log.Printf("scoreboard %s listening on %s", version, server.Addr)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Print(err)
	}
}

// checkHealth is the container's health check: the image has no shell and
// no curl, so the binary asks itself.
func checkHealth(url string) int {
	client := http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintln(os.Stderr, resp.Status)
		return 1
	}
	return 0
}

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

// deleteExpiredBoards deletes unused boards when the server starts and
// every hour after.
func deleteExpiredBoards(ctx context.Context, store *Store) {
	tick := time.NewTicker(time.Hour)
	defer tick.Stop()
	for {
		if n, err := store.DeleteExpired(); err != nil {
			slog.Error("could not delete unused boards", "error", err)
		} else if n > 0 {
			slog.Info("deleted unused boards", "count", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
