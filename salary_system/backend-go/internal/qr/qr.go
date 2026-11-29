package qr

import (
	"bytes"
	"fmt"

	qrcode "github.com/skip2/go-qrcode"
)

// GenerateSVG builds a clean SVG QR code for a worker check-in URL.
func GenerateSVG(content string) ([]byte, error) {
	code, err := qrcode.New(content, qrcode.Medium)
	if err != nil {
		return nil, err
	}
	code.DisableBorder = false
	bitmap := code.Bitmap()
	if len(bitmap) == 0 {
		return nil, fmt.Errorf("empty QR bitmap")
	}

	size := len(bitmap)
	cell := 8
	dim := size * cell

	var buf bytes.Buffer
	fmt.Fprintf(&buf, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" width="%d" height="%d" shape-rendering="crispEdges">`, dim, dim, dim, dim)
	fmt.Fprintf(&buf, `<rect width="%d" height="%d" fill="#ffffff"/>`, dim, dim)
	buf.WriteString(`<path fill="#111827" d="`)
	for y, row := range bitmap {
		for x, dark := range row {
			if dark {
				fmt.Fprintf(&buf, "M%d,%dh%dv%dh-%dz", x*cell, y*cell, cell, cell, cell)
			}
		}
	}
	buf.WriteString(`"/>`)
	buf.WriteString(`</svg>`)
	return buf.Bytes(), nil
}
