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
// For a macOS/Colima node add GARAGE_TUI_LIVE_PLATFORM=darwin.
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
	platform := os.Getenv("GARAGE_TUI_LIVE_PLATFORM")
	if platform == "darwin" {
		// What clusterconn sets from the saved config for a Colima node.
		c.DockerBin, c.DockerHost = "/usr/local/bin/docker", "unix:///Users/"+c.User+"/.colima/default/docker.sock"
	}
	col := &Collector{Runner: c, DockerCommand: c.DockerCommand, DataDir: os.Getenv("GARAGE_TUI_LIVE_DATADIR"), Platform: platform}
	ctx := context.Background()
	capture := os.Getenv("GARAGE_TUI_CAPTURE")
	for i := 1; i <= 2; i++ {
		if i == 2 {
			time.Sleep(2 * time.Second)
		}
		if capture != "" {
			script := linuxScript(dirExpr(col.DataDir), col.resolveContainer(ctx))
			if platform == "darwin" {
				script = darwinScript(dirExpr(col.DataDir))
			}
			out, err := c.Run(ctx, script)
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
		if st.VM != nil {
			t.Logf("        VM: cpu=%v%% of %d, mem %d/%d MiB, net rx=%v tx=%v, disk %s r=%v w=%v busy=%v",
				deref(st.VM.CPUPercent), st.VM.CPUs, st.VM.MemUsed>>20, st.VM.MemTotal>>20,
				deref(st.VM.NetRxBps), deref(st.VM.NetTxBps), st.VM.DiskDevice, deref(st.VM.DiskReadB), deref(st.VM.DiskWriteB), deref(st.VM.DiskBusy))
		} else if st.VMError != "" {
			t.Logf("        VM error: %s", st.VMError)
		}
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
