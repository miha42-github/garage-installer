package hoststats

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"garage-tui/internal/sshexec"
)

// TestLiveHostStats polls a real node twice and logs the result; read-only.
//
//	GARAGE_TUI_LIVE_HOST=linux-node GARAGE_TUI_LIVE_USER=garage GARAGE_TUI_LIVE_DATADIR='~/garage/data' go test ./internal/hoststats -run Live -v
//
// With GARAGE_TUI_CAPTURE=name it also saves both raw outputs as
// testdata/name.{1,2}.txt for the golden tests.
func TestLiveHostStats(t *testing.T) {
	host := os.Getenv("GARAGE_TUI_LIVE_HOST")
	if host == "" {
		t.Skip("GARAGE_TUI_LIVE_HOST not set")
	}
	c, err := sshexec.NewClient(host, 0, os.Getenv("GARAGE_TUI_LIVE_USER"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	col := &Collector{Runner: c, DockerCommand: c.DockerCommand, DataDir: os.Getenv("GARAGE_TUI_LIVE_DATADIR")}
	ctx := context.Background()
	capture := os.Getenv("GARAGE_TUI_CAPTURE")
	for i := 1; i <= 2; i++ {
		if i == 2 {
			time.Sleep(2 * time.Second)
		}
		if capture != "" {
			out, err := c.Run(ctx, linuxScript(dirExpr(col.DataDir), col.resolveContainer(ctx)))
			if err != nil {
				t.Fatal(err)
			}
			p := filepath.Join("testdata", capture+"."+string(rune('0'+i))+".txt")
			if err := os.WriteFile(p, out, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		st, err := col.Poll(ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("poll %d: cpu=%v%% of %d, mem %d/%d MiB, load %v, net %v rx=%v tx=%v, disk %s r=%v w=%v busy=%v",
			i, deref(st.CPUPercent), st.CPUs, st.MemUsed>>20, st.MemTotal>>20, st.Load, st.NetIfaces,
			deref(st.NetRxBps), deref(st.NetTxBps), st.DiskDevice, deref(st.DiskReadB), deref(st.DiskWriteB), deref(st.DiskBusy))
		if st.Container != nil {
			t.Logf("        container cpu=%v%% mem=%d MiB limit=%d", deref(st.Container.CPUPercent), st.Container.MemBytes>>20, st.Container.MemLimit)
		} else {
			t.Logf("        container: none")
		}
	}
}

func deref(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}
