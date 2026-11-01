package cockpit

import (
	"fmt"
	"io"
	"strings"

	"github.com/mdp/qrterminal/v3"
	"rsc.io/qr"
)

// WriteTerminalQR renders a compact half-block QR code for terminal pairing.
func WriteTerminalQR(w io.Writer, text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	qrterminal.GenerateHalfBlock(text, qrterminal.L, w)
}

// RenderQRSVG generates a clean, self-contained SVG QR code with zero external
// assets, suitable for inline embedding or serving at /api/qr.svg.
func RenderQRSVG(text string) (string, error) {
	if strings.TrimSpace(text) == "" {
		return "", fmt.Errorf("qr payload is empty")
	}
	code, err := qr.Encode(text, qr.L)
	if err != nil {
		return "", fmt.Errorf("encode qr: %w", err)
	}
	size := code.Size
	const margin = 2
	total := size + margin*2

	var b strings.Builder
	b.Grow(total * total * 12)
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" shape-rendering="crispEdges" role="img" aria-label="Mobile pairing QR code">`, total, total)
	fmt.Fprintf(&b, `<rect width="%d" height="%d" fill="#ffffff"/>`, total, total)
	b.WriteString(`<path fill="#111827" d="`)
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			if code.Black(x, y) {
				fmt.Fprintf(&b, "M%d,%dh1v1h-1z", x+margin, y+margin)
			}
		}
	}
	b.WriteString(`"/></svg>`)
	return b.String(), nil
}
