package main

import (
	"fmt"
	"net/http"
	"strings"

	"rsc.io/qr"
)

// qrQuietZone is the blank margin, in modules, that scanners need around
// the code.
const qrQuietZone = 4

// qrSVG draws text as a QR code: black modules on a white square.
func qrSVG(text string) (string, error) {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return "", err
	}
	side := code.Size + 2*qrQuietZone
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges">`, side, side)
	b.WriteString(`<rect width="100%" height="100%" fill="#fff"/><path fill="#000" d="`)
	for y := range code.Size {
		for x := range code.Size {
			if code.Black(x, y) {
				fmt.Fprintf(&b, "M%d %dh1v1h-1z", x+qrQuietZone, y+qrQuietZone)
			}
		}
	}
	b.WriteString(`"/></svg>`)
	return b.String(), nil
}

func serveQR(w http.ResponseWriter, text string) {
	svg, err := qrSVG(text)
	if err != nil {
		http.Error(w, "cannot draw this link as a QR code", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "image/svg+xml")
	w.Header().Set("Cache-Control", "max-age=3600")
	_, _ = w.Write([]byte(svg))
}
