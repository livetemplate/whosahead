package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/livetemplate/livetemplate"
)

// The server and the browser client speak a protocol with no version
// handshake, so the client served from the binary must be the one this
// livetemplate release names.
func TestVendoredClient_MatchesLivetemplate(t *testing.T) {
	raw, err := staticFS.ReadFile("static/CLIENT_VERSION")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(raw)); got != livetemplate.ClientVersion {
		t.Errorf("static/ holds client %s but livetemplate needs %s: run scripts/vendor-client.sh", got, livetemplate.ClientVersion)
	}
}

func TestStatic_IsServedWithAnETag(t *testing.T) {
	handler := Handler(newTestStore(t), Config{})
	get := func(path, ifNoneMatch string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		if ifNoneMatch != "" {
			r.Header.Set("If-None-Match", ifNoneMatch)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}

	for path, contentType := range map[string]string{
		"/static/livetemplate-client.js": "text/javascript",
		"/static/livetemplate.css":       "text/css",
		"/static/style.css":              "text/css",
		"/static/clock.js":               "text/javascript",
	} {
		w := get(path, "")
		etag := w.Header().Get("ETag")
		if w.Code != http.StatusOK || etag == "" || w.Body.Len() == 0 || !strings.HasPrefix(w.Header().Get("Content-Type"), contentType) {
			t.Errorf("%s: HTTP %d, ETag %q, %d bytes, type %q", path, w.Code, etag, w.Body.Len(), w.Header().Get("Content-Type"))
			continue
		}
		if again := get(path, etag); again.Code != http.StatusNotModified || again.Body.Len() != 0 {
			t.Errorf("%s with its ETag: HTTP %d with %d bytes, want 304 with none", path, again.Code, again.Body.Len())
		}
	}
	for _, path := range []string{"/static/CLIENT_VERSION", "/static/livetemplate-client.LICENSE", "/static/nosuch.js", "/static/"} {
		if w := get(path, ""); w.Code != http.StatusNotFound {
			t.Errorf("%s: HTTP %d, want 404", path, w.Code)
		}
	}
}

func TestHealth_FollowsTheDatabase(t *testing.T) {
	store := newTestStore(t)
	handler := Handler(store, Config{})
	check := func() int {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/healthz", nil))
		return w.Code
	}
	if got := check(); got != http.StatusOK {
		t.Errorf("with the database open: HTTP %d, want 200", got)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if got := check(); got != http.StatusServiceUnavailable {
		t.Errorf("with the database closed: HTTP %d, want 503", got)
	}
}
