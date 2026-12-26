package scoreboard

import (
	"fmt"
	"net/http"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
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

// serveQR serves a board's public link as a QR code.
func (a *App) serveQR(e *core.RequestEvent) error {
	svg, err := qrSVG(a.origin(e.Request) + "/b/" + e.Request.PathValue("id"))
	if err != nil {
		return e.InternalServerError("cannot draw this link as a QR code", err)
	}
	e.Response.Header().Set("Cache-Control", "max-age=3600")
	return e.Blob(http.StatusOK, "image/svg+xml", []byte(svg))
}
