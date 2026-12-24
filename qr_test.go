package main

import (
	"image"
	"image/color"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
)

var (
	svgSide   = regexp.MustCompile(`viewBox="0 0 (\d+) (\d+)"`)
	svgModule = regexp.MustCompile(`M(\d+) (\d+)h1v1h-1z`)
)

// scanSVG reads a QR code back from the SVG that qrSVG draws, the way a
// phone camera would.
func scanSVG(t *testing.T, svg string) string {
	t.Helper()
	const scale = 8
	m := svgSide.FindStringSubmatch(svg)
	if m == nil {
		t.Fatalf("no viewBox in %.80s", svg)
	}
	side, _ := strconv.Atoi(m[1])
	img := image.NewGray(image.Rect(0, 0, side*scale, side*scale))
	for i := range img.Pix {
		img.Pix[i] = 0xff
	}
	for _, mod := range svgModule.FindAllStringSubmatch(svg, -1) {
		x, _ := strconv.Atoi(mod[1])
		y, _ := strconv.Atoi(mod[2])
		for dy := range scale {
			for dx := range scale {
				img.SetGray(x*scale+dx, y*scale+dy, color.Gray{})
			}
		}
	}
	bitmap, err := gozxing.NewBinaryBitmapFromImage(img)
	if err != nil {
		t.Fatal(err)
	}
	result, err := qrcode.NewQRCodeReader().Decode(bitmap, nil)
	if err != nil {
		t.Fatalf("the QR code does not scan: %v", err)
	}
	return result.GetText()
}

func TestQR_ScansToThePublicLink(t *testing.T) {
	store := newTestStore(t)
	id, key := createBoard(t, store, "League", KindLeaderboard)

	for _, tc := range []struct {
		name, forwardedProto string
		trust                bool
		want                 string
	}{
		{"plain", "", false, "http://scores.example/b/" + id},
		{"behind a TLS proxy", "https", true, "https://scores.example/b/" + id},
		{"forged header without a proxy", "https", false, "http://scores.example/b/" + id},
	} {
		t.Run(tc.name, func(t *testing.T) {
			handler := Handler(store, Config{TrustForwardedHeaders: tc.trust})
			r := httptest.NewRequest(http.MethodGet, "/b/"+id+"/qr.svg", nil)
			r.Host = "scores.example"
			if tc.forwardedProto != "" {
				r.Header.Set("X-Forwarded-Proto", tc.forwardedProto)
			}
			w := httptest.NewRecorder()
			handler.ServeHTTP(w, r)
			if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/svg+xml" {
				t.Fatalf("got HTTP %d with type %q", w.Code, w.Header().Get("Content-Type"))
			}
			got := scanSVG(t, w.Body.String())
			if got != tc.want {
				t.Errorf("the QR code scans to %q, want %q", got, tc.want)
			}
			if strings.Contains(got, key) {
				t.Error("the QR code carries the control key")
			}
		})
	}

	r := httptest.NewRequest(http.MethodGet, "/b/nosuchboard/qr.svg", nil)
	w := httptest.NewRecorder()
	Handler(store, Config{}).ServeHTTP(w, r)
	if w.Code != http.StatusNotFound {
		t.Errorf("QR code for an unknown board: got HTTP %d, want 404", w.Code)
	}
}
