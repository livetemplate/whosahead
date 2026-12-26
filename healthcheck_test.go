package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The container's user may write only to the data folder, so a health check
// that opened a database would always fail there.
func TestHealthcheck_WritesNothing(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "whosahead")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}

	for status, wantHealthy := range map[int]bool{http.StatusOK: true, http.StatusServiceUnavailable: false} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
		}))
		defer server.Close()

		cmd := exec.Command(bin, "healthcheck", server.URL)
		cmd.Dir = t.TempDir()
		out, err := cmd.CombinedOutput()
		if healthy := err == nil; healthy != wantHealthy {
			t.Errorf("a server that answers %d: healthy = %v, want %v\n%s", status, healthy, wantHealthy, out)
		}
		for _, dir := range []string{cmd.Dir, filepath.Dir(bin)} {
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range entries {
				if e.Name() != filepath.Base(bin) {
					t.Errorf("the health check created %s", e.Name())
				}
			}
		}
	}
}
