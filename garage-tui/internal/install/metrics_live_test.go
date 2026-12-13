package install

import (
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"os"
	"sort"
	"testing"
	"time"

	"github.com/minio/minio-go/v7"

	"garage-tui/internal/config"
	"garage-tui/internal/garage"
	"garage-tui/internal/metrics"
	"garage-tui/internal/sshexec"
)

// TestLiveMetricsLoad is the Phase 4 M1 / §8 load check. It scrapes
// /metrics, generates known S3 traffic in a scratch bucket (block-sized
// objects, so data is written as blocks rather than inline, plus one
// request for a missing object), scrapes again, and reports which metric
// families appeared and what the rates were. The scratch bucket, key and
// objects are always deleted.
//
// It WRITES to the cluster, so it needs its own opt-in, and only works
// for clusters garage-tui installed (it needs the metrics token from the
// cluster file):
//
//	GARAGE_TUI_LIVE_CLUSTER=linux-node go test ./internal/install -run LiveMetricsLoad -v
func TestLiveMetricsLoad(t *testing.T) {
	name := os.Getenv("GARAGE_TUI_LIVE_CLUSTER")
	if name == "" {
		t.Skip("GARAGE_TUI_LIVE_CLUSTER not set")
	}
	path, err := config.ClusterPath(name)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	n := cfg.Nodes[0]
	c, err := sshexec.NewClient(n.Host, 0, n.SSHUser)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.DockerBin, c.DockerHost = n.DockerBin, n.DockerHost
	port := cfg.Cluster.Ports.Admin
	if port == 0 {
		port = Ports.Admin
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	before, err := metrics.Fetch(ctx, c, port, cfg.Cluster.MetricsToken)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("before: %d families", len(before.Families))

	// 2 MiB: two 1 MiB blocks each. Every object gets its own random
	// content, because Garage deduplicates identical blocks.
	const objects, size = 3, 2 << 20
	logf := func(f string, a ...any) { t.Logf(f, a...) }
	err = WithScratchBucket(ctx, c, garage.New(c), cfg.Cluster.S3Region(), logf, func(s3 *minio.Client, bucket string) error {
		var written []string
		defer func() {
			for _, k := range written {
				if err := s3.RemoveObject(context.Background(), bucket, k, minio.RemoveObjectOptions{}); err != nil {
					t.Errorf("removing %s: %v", k, err)
				}
			}
		}()
		for i := 0; i < objects; i++ {
			body := make([]byte, size)
			_, _ = rand.Read(body)
			k := fmt.Sprintf("load-%d.bin", i)
			var perr error
			for attempt := 0; attempt < 5; attempt++ {
				if _, perr = s3.PutObject(ctx, bucket, k, bytes.NewReader(body), size, minio.PutObjectOptions{}); perr == nil {
					break
				}
				time.Sleep(time.Second)
			}
			if perr != nil {
				return fmt.Errorf("put %s: %w", k, perr)
			}
			written = append(written, k)
			obj, err := s3.GetObject(ctx, bucket, k, minio.GetObjectOptions{})
			if err != nil {
				return err
			}
			got, err := io.ReadAll(obj)
			obj.Close()
			if err != nil || len(got) != size {
				return fmt.Errorf("get %s: %d bytes, %v", k, len(got), err)
			}
		}
		// One deliberate error: a missing object.
		if _, err := s3.StatObject(ctx, bucket, "does-not-exist", minio.StatObjectOptions{}); err == nil {
			return fmt.Errorf("stat of a missing object succeeded")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	after, err := metrics.Fetch(ctx, c, port, cfg.Cluster.MetricsToken)
	if err != nil {
		t.Fatal(err)
	}
	var added []string
	for f := range after.Families {
		if !before.Has(f) {
			added = append(added, f+" ("+after.Families[f].Type+")")
		}
	}
	sort.Strings(added)
	t.Logf("after: %d families; new since the load: %v", len(after.Families), added)

	report := func(name string, want metrics.Labels) {
		r, ok, reset := metrics.Rate(before, after, name, want)
		t.Logf("  %-32s %v rate=%.2f/s ok=%v reset=%v", name, want, r, ok, reset)
	}
	for _, ep := range after.LabelValues("api_s3_request_counter", "api_endpoint") {
		report("api_s3_request_counter", metrics.Labels{"api_endpoint": ep})
	}
	for _, ep := range after.LabelValues("api_s3_error_counter", "api_endpoint") {
		report("api_s3_error_counter", metrics.Labels{"api_endpoint": ep})
	}
	report("block_bytes_written", nil)
	report("block_bytes_read", nil)
	if h, ok := after.Histogram("api_s3_request_duration", metrics.Labels{"api_endpoint": "PutObject"}); ok {
		hb, _ := before.Histogram("api_s3_request_duration", metrics.Labels{"api_endpoint": "PutObject"})
		d, _ := h.Sub(hb)
		p50, _ := d.Quantile(0.5)
		p95, _ := d.Quantile(0.95)
		mean, _ := d.Mean()
		t.Logf("  PutObject during load: n=%.0f mean=%.1fms p50~%.1fms p95~%.1fms", d.Count, mean*1000, p50*1000, p95*1000)
	}
	if w, ok := after.Sum("block_bytes_written", nil); !ok || w < objects*size {
		t.Errorf("block_bytes_written = %v %v, want >= %d", w, ok, objects*size)
	}
	if !after.Has("api_s3_error_counter") {
		t.Error("api_s3_error_counter still absent after a failing request")
	}
}
