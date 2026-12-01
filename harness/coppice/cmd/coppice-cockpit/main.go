// Command coppice-cockpit is a deprecation shim pointing operators to
// the unified `coppice web` and `coppice web serve` server.
package main

import (
	"fmt"
	"io"
	"os"
)

const deprecationLine = "coppice-cockpit is merged into 'coppice web serve'. Run 'coppice web' (loopback) or 'coppice web serve --tls tailscale --qr' (mobile)."

const usageText = `coppice-cockpit (deprecated)

coppice-cockpit is merged into 'coppice web serve'.

Use:
  coppice web
  coppice web serve --tls tailscale --qr
  coppice web serve --bind-tailscale-http --listen <tailscale-ip>:9443 --qr
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	for _, a := range args {
		if a == "-h" || a == "--help" || a == "help" {
			fmt.Fprint(stdout, usageText)
			return 0
		}
	}
	fmt.Fprintln(stderr, deprecationLine)
	return 1
}
