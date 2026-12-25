// Command whosahead serves live scoreboards: one link changes the score,
// and every page that shows the board updates. It is a PocketBase app with
// live pages from lvtpb, so it takes PocketBase's commands and flags:
//
//	whosahead serve                                  on http://127.0.0.1:8090, data in ./pb_data
//	whosahead serve --http=0.0.0.0:8080 --dir=/data  for a server or a container
//	whosahead serve --dev                            also serves PocketBase's dashboard at /_/
//	whosahead superuser upsert EMAIL PASSWORD        an account for the dashboard
//	whosahead healthcheck [URL]                      exit 0 if a running server is healthy
//	whosahead --version
//
// The environment sets what depends on where the server runs:
//
//	CLIENT_IP_HEADER  header in which the host's proxy puts the visitor's
//	         address, such as Fly-Client-IP; used to limit new boards
//	LVT_TRUST_FORWARDED_HEADERS  true behind a reverse proxy that adds the
//	         visitor's address at the end of X-Forwarded-For; false when no
//	         proxy stands in front of the server
//	LVT_ALLOWED_ORIGINS  and livetemplate's other LVT_* settings
package main

import (
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase"
	"ganigeorgiev.com/pocketbase/pocketbase/plugins/migratecmd"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/osutils"
	"github.com/livetemplate/livetemplate"
	"github.com/spf13/cobra"
)

// version is set when a release is built.
var version = "dev"

const defaultHealthURL = "http://127.0.0.1:8080/api/health"

func main() {
	env, err := livetemplate.LoadEnvConfig()
	if err != nil {
		log.Fatalf("load configuration: %v", err)
	}
	if err := env.Validate(); err != nil {
		log.Fatalf("invalid configuration: %v", err)
	}

	app := pocketbase.New()
	app.RootCmd.Version = version
	app.RootCmd.AddCommand(&cobra.Command{
		Use:   "healthcheck [URL]",
		Short: "Asks a running server whether it is healthy (default " + defaultHealthURL + ")",
		Args:  cobra.MaximumNArgs(1),
		Run: func(_ *cobra.Command, args []string) {
			url := defaultHealthURL
			if len(args) == 1 {
				url = args[0]
			}
			os.Exit(checkHealth(url))
		},
	})
	// Under go run, a change to a collection in the dashboard writes a
	// migration into migrations/, so the schema stays in the repository.
	migratecmd.MustRegister(app, app.RootCmd, migratecmd.Config{
		Dir:         "migrations",
		Automigrate: osutils.IsProbablyGoRun(),
	})
	_, err = Setup(app, Config{
		TrustForwardedHeaders: env.TrustForwardedHeaders,
		TrustForwardedFor:     envIsTrue("LVT_TRUST_FORWARDED_HEADERS"),
		ClientIPHeader:        os.Getenv("CLIENT_IP_HEADER"),
	})
	if err != nil {
		log.Fatal(err)
	}
	if err := app.Start(); err != nil {
		log.Fatal(err)
	}
}

// checkHealth is the container's health check: the image has no shell and
// no curl, so the binary asks the server itself.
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

// envIsTrue reports whether a setting was switched on in so many words. A
// default does not count: who a visitor is must not rest on one.
func envIsTrue(name string) bool {
	on, err := strconv.ParseBool(os.Getenv(name))
	return err == nil && on
}
