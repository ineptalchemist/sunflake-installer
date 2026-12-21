package engine

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// CacheURL is what the installer fetches to know the network is up:
// nixos-install downloads the system from the same host.
const CacheURL = "https://cache.nixos.org/nix-cache-info"

// NetworkHelp tells a human without a network what to do. It is printed with
// the refusal because the TUI cannot be read while the probe is the blocker;
// the TUI shows the same sentence.
const NetworkHelp = "Connect the network with nmtui, or press Ctrl-Alt-F2 for a root shell and use nmcli, then come back with Ctrl-Alt-F1."

// NetResult is the outcome of the network probe.
type NetResult struct {
	OK     bool
	Detail string // what happened, in one line
	Took   time.Duration
}

func (n NetResult) String() string {
	state := "failed"
	if n.OK {
		state = "ok"
	}
	return fmt.Sprintf("network %s: %s (%s)", state, n.Detail, n.Took.Round(time.Millisecond))
}

// ProbeNetwork fetches url once, with a ten-second limit.
func ProbeNetwork(ctx context.Context, url string) NetResult {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	start := time.Now()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return NetResult{Detail: err.Error(), Took: time.Since(start)}
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return NetResult{Detail: trimProbePrefix(err.Error(), url), Took: time.Since(start)}
	}
	defer resp.Body.Close()
	// Drain a little so the connection can be reused; the body is not read.
	io.CopyN(io.Discard, resp.Body, 1<<10)
	if resp.StatusCode != http.StatusOK {
		return NetResult{Detail: fmt.Sprintf("HTTP %d from %s", resp.StatusCode, url), Took: time.Since(start)}
	}
	return NetResult{OK: true, Detail: fmt.Sprintf("HTTP 200 from %s", url), Took: time.Since(start)}
}

// trimProbePrefix removes the `Get "url": ` prefix Go puts on transport
// errors, which would repeat the URL on a narrow screen.
func trimProbePrefix(msg, url string) string {
	return strings.TrimPrefix(msg, `Get "`+url+`": `)
}
