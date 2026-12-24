package main

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"io/fs"
	"net/http"
	"path"
	"time"
)

// The browser needs nothing from any other host: the livetemplate client is
// served from the binary too. scripts/vendor-client.sh fetches the version
// that matches the livetemplate module.
//
//go:embed static
var staticFS embed.FS

type staticFile struct {
	body []byte
	etag string
}

// staticFiles holds the scripts and stylesheets served under /static/.
var staticFiles = func() map[string]staticFile {
	files := map[string]staticFile{}
	entries, err := fs.ReadDir(staticFS, "static")
	if err != nil {
		panic(err)
	}
	for _, entry := range entries {
		if ext := path.Ext(entry.Name()); ext != ".js" && ext != ".css" {
			continue
		}
		body, err := fs.ReadFile(staticFS, "static/"+entry.Name())
		if err != nil {
			panic(err)
		}
		sum := sha256.Sum256(body)
		files[entry.Name()] = staticFile{body: body, etag: `"` + hex.EncodeToString(sum[:8]) + `"`}
	}
	return files
}()

// serveStatic serves a static file. The browser keeps a copy and asks each
// time whether it is still current, so a new release reaches every page
// without waiting for a cache to expire.
func serveStatic(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("file")
	file, ok := staticFiles[name]
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("ETag", file.etag)
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(file.body))
}
