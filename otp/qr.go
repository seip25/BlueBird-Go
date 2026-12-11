package otp

import (
	"encoding/base64"
	"fmt"
	"strings"

	"rsc.io/qr"
)

// QRDataURI encodes text as a PNG QR code and returns a data:image/png;base64,... URI.
func QRDataURI(text string) (string, error) {
	code, err := qr.Encode(strings.TrimSpace(text), qr.M)
	if err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(code.PNG()), nil
}

// QRSVG encodes text as a crisp inline SVG QR code with a quiet zone.
func QRSVG(text string) (string, error) {
	code, err := qr.Encode(strings.TrimSpace(text), qr.M)
	if err != nil {
		return "", err
	}
	const margin = 4
	size := code.Size
	total := size + margin*2
	var path strings.Builder
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			if code.Black(x, y) {
				fmt.Fprintf(&path, "M%d,%dh1v1h-1z", x+margin, y+margin)
			}
		}
	}
	return fmt.Sprintf(
		`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges" role="img" aria-label="QR Code" class="h-48 w-48 rounded-lg bg-white"><rect width="%d" height="%d" fill="#ffffff"/><path d="%s" fill="#09090b"/></svg>`,
		total, total, total, total, path.String(),
	), nil
}
