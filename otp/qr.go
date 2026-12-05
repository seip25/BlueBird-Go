package otp

import (
	"encoding/base64"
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
