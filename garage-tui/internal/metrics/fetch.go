package metrics

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"
)

// Dialer opens a connection as seen from the node; *sshexec.Client
// satisfies it, so the scrape goes through the existing SSH connection
// to the node's 127.0.0.1 and no port is exposed.
type Dialer interface {
	Dial(network, addr string) (net.Conn, error)
}

// ErrUnauthorized means /metrics wants a token we don't have (or ours is
// wrong).
type ErrUnauthorized struct{ Status int }

func (e ErrUnauthorized) Error() string {
	return fmt.Sprintf("metrics endpoint refused the request (HTTP %d): metrics token missing or wrong", e.Status)
}

// Fetch scrapes http://127.0.0.1:<adminPort>/metrics on the node. token
// may be empty. The token is only ever put in the request header.
func Fetch(ctx context.Context, d Dialer, adminPort int, token string) (*Sample, error) {
	addr := fmt.Sprintf("127.0.0.1:%d", adminPort)
	tr := &http.Transport{
		DialContext:       func(context.Context, string, string) (net.Conn, error) { return d.Dial("tcp", addr) },
		DisableKeepAlives: true,
	}
	hc := &http.Client{Transport: tr, Timeout: 10 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/metrics", nil)
	if err != nil {
		return nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("scraping %s/metrics: %w", addr, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, ErrUnauthorized{Status: resp.StatusCode}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("scraping %s/metrics: HTTP %d", addr, resp.StatusCode)
	}
	return Parse(io.LimitReader(resp.Body, 32<<20), time.Now())
}
