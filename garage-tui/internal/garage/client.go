package garage

import (
	"context"
	"encoding/json"
	"fmt"
)

// Runner is the subset of sshexec.Client that Client needs. Depending on
// this narrow interface (rather than *sshexec.Client directly) is what
// lets client_test.go exercise real captured JSON (testdata/*.json)
// without any SSH connection at all.
type Runner interface {
	JSONAPI(ctx context.Context, verb string) ([]byte, error)
}

// Client wraps a Runner and decodes the specific json-api verbs Phase 1
// needs into typed structs.
type Client struct {
	Runner Runner
}

// New wraps runner (typically an *sshexec.Client) as a garage.Client.
func New(runner Runner) *Client {
	return &Client{Runner: runner}
}

func (c *Client) call(ctx context.Context, verb string, out interface{}) error {
	raw, err := c.Runner.JSONAPI(ctx, verb)
	if err != nil {
		return fmt.Errorf("%s: %w", verb, err)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%s: decoding response: %w", verb, err)
	}
	return nil
}

// GetClusterStatus runs `json-api GetClusterStatus`.
func (c *Client) GetClusterStatus(ctx context.Context) (*ClusterStatus, error) {
	var status ClusterStatus
	if err := c.call(ctx, "GetClusterStatus", &status); err != nil {
		return nil, err
	}
	return &status, nil
}

// GetClusterHealth runs `json-api GetClusterHealth`.
func (c *Client) GetClusterHealth(ctx context.Context) (*ClusterHealth, error) {
	var health ClusterHealth
	if err := c.call(ctx, "GetClusterHealth", &health); err != nil {
		return nil, err
	}
	return &health, nil
}

// ListBuckets runs `json-api ListBuckets`.
func (c *Client) ListBuckets(ctx context.Context) ([]Bucket, error) {
	var buckets []Bucket
	if err := c.call(ctx, "ListBuckets", &buckets); err != nil {
		return nil, err
	}
	return buckets, nil
}

// ListKeys runs `json-api ListKeys`.
func (c *Client) ListKeys(ctx context.Context) ([]Key, error) {
	var keys []Key
	if err := c.call(ctx, "ListKeys", &keys); err != nil {
		return nil, err
	}
	return keys, nil
}
