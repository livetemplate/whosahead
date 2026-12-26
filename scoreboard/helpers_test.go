package scoreboard

import (
	"net/http"
	"testing"

	"ganigeorgiev.com/pocketbase/pocketbase/apis"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
)

// newTestApp starts the scoreboard on a PocketBase app that keeps its data
// in dir, without serving it.
func newTestApp(t testing.TB, dir string, cfg Config) (*App, core.App) {
	t.Helper()
	return newTestAppOn(t, core.BaseAppConfig{DataDir: dir}, cfg)
}

func newTestAppOn(t testing.TB, base core.BaseAppConfig, cfg Config) (*App, core.App) {
	t.Helper()
	pb := core.NewBaseApp(base)
	a, err := Setup(pb, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := pb.Bootstrap(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pb.ResetBootstrapState() })
	if err := pb.RunAllMigrations(); err != nil {
		t.Fatal(err)
	}
	return a, pb
}

// newTestHandler is the server's handler, as PocketBase builds it when it
// starts to serve, for requests that need no listener.
func newTestHandler(t testing.TB, cfg Config) (http.Handler, *App) {
	t.Helper()
	return newTestHandlerOn(t, core.BaseAppConfig{DataDir: t.TempDir()}, cfg)
}

func newTestHandlerOn(t testing.TB, base core.BaseAppConfig, cfg Config) (http.Handler, *App) {
	t.Helper()
	a, pb := newTestAppOn(t, base, cfg)
	router, err := apis.NewRouter(pb)
	if err != nil {
		t.Fatal(err)
	}
	var handler http.Handler
	event := &core.ServeEvent{App: pb, Router: router, Server: &http.Server{}}
	err = pb.OnServe().Trigger(event, func(e *core.ServeEvent) error {
		mux, err := e.Router.BuildMux()
		handler, e.Server.Handler = mux, mux
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return handler, a
}
