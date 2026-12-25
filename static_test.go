package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStatic_IsServedWithAnETag(t *testing.T) {
	handler, _ := newTestHandler(t, Config{})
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
		"/static/style.css": "text/css",
		"/static/clock.js":  "text/javascript",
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
	for _, path := range []string{"/static/nosuch.js", "/static/"} {
		if w := get(path, ""); w.Code != http.StatusNotFound {
			t.Errorf("%s: HTTP %d, want 404", path, w.Code)
		}
	}
}

func TestHealth_AnswersWithoutSigningIn(t *testing.T) {
	handler, _ := newTestHandler(t, Config{})
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/health", nil))
	if w.Code != http.StatusOK {
		t.Errorf("health check: HTTP %d, want 200", w.Code)
	}
}
