package main

import (
	"crypto/sha512"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/livetemplate/livetemplate"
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

// clientTags returns the integrity value of the tag for each of the two
// files that a board's pages load from the CDN, as the server renders them.
func clientTags(t *testing.T) map[string]string {
	t.Helper()
	handler, a := newTestHandler(t, Config{})
	id, key := createBoard(t, a.store, "Final", KindMatch)
	found := map[string]string{}
	for _, path := range []string{"/b/" + id, "/c/" + id + "/" + key} {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.Header.Set("Accept", "text/html")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: HTTP %d", path[:3], w.Code)
		}
		for _, url := range []string{livetemplate.ClientScriptURL, livetemplate.ClientStyleURL} {
			tag := regexp.MustCompile(`<(?:script|link)[^>]*"` + regexp.QuoteMeta(url) + `"[^>]*>`).FindString(w.Body.String())
			integrity := regexp.MustCompile(`integrity="(sha384-[A-Za-z0-9+/=]+)"`).FindStringSubmatch(tag)
			if integrity == nil || !strings.Contains(tag, `crossorigin="anonymous"`) {
				t.Fatalf("%s loads %s with the tag %q, want an integrity hash and crossorigin=\"anonymous\"", path[:3], url, tag)
			}
			if had, ok := found[url]; ok && had != integrity[1] {
				t.Errorf("the two pages name different hashes for %s: %s and %s", url, had, integrity[1])
			}
			found[url] = integrity[1]
		}
	}
	return found
}

// TestClient_PagesPinTheCDNFiles: the board pages load the livetemplate
// client from a CDN, and the scorekeeper's page has the control key in its
// address. Each tag names the hash of its file, so a browser refuses a file
// that the CDN changed.
//
// The hashes are of the files at pinnedClient. livetemplate picks the
// client's version, so after an upgrade the addresses name other files:
// run TestClient_HashesAreOfTheCDNFiles, put the hashes it prints into the
// two page templates, and set pinnedClient.
func TestClient_PagesPinTheCDNFiles(t *testing.T) {
	const pinnedClient = "0.39.8"
	clientTags(t)
	if livetemplate.ClientVersion != pinnedClient {
		t.Errorf("livetemplate now loads client %s, and the hashes in the page templates are of %s", livetemplate.ClientVersion, pinnedClient)
	}
}

// TestClient_HashesAreOfTheCDNFiles reads both files from the CDN and
// compares them with the hashes in the pages. With a wrong hash a browser
// loads no client, and the pages stop updating.
func TestClient_HashesAreOfTheCDNFiles(t *testing.T) {
	for url, pinned := range clientTags(t) {
		resp, err := http.Get(url)
		if err != nil {
			t.Fatalf("read %s: %v", url, err)
		}
		body, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("read %s: HTTP %d, %v", url, resp.StatusCode, err)
		}
		sum := sha512.Sum384(body)
		if want := "sha384-" + base64.StdEncoding.EncodeToString(sum[:]); pinned != want {
			t.Errorf("%s: the pages name %s, and the file is %s", url, pinned, want)
		}
	}
}
