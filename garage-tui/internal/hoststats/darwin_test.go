package hoststats

import (
	"math"
	"os"
	"testing"
	"time"
)

// testdata/darwin-node.{1,2}.txt are two readings of mac-node-1 (macOS
// 26.5, M4 Max, Colima) taken by TestLiveHostStats with
// GARAGE_TUI_LIVE_PLATFORM=darwin; netstat's MAC and IP addresses
// replaced. Its data dir sits on APFS volume disk3s5, physical disk0.
func loadDarwin(t *testing.T, name string, at time.Time) *Raw {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	r, err := ParseDarwin(string(b), at, "disk0")
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestParseDarwinCapture(t *testing.T) {
	t0 := time.Unix(1796736700, 0)
	r1 := loadDarwin(t, "darwin-node.1.txt", t0)
	if r1.Platform != "darwin" || r1.CPUs != 16 || r1.MemTotal != 128<<30 {
		t.Errorf("platform %q cpus %d mem %d", r1.Platform, r1.CPUs, r1.MemTotal)
	}
	// Activity Monitor's "used": (active+inactive+speculative+wired+compressor
	// - purgeable - file-backed) pages of 16 KiB, from the capture's vm_stat.
	if want := uint64(28755247104); r1.MemUsedDirect != want || !r1.HasMemUsed {
		t.Errorf("mem used %d, want %d", r1.MemUsedDirect, want)
	}
	if len(r1.NetIfaces) != 1 || r1.NetIfaces[0] != "en0" || r1.NetRx == 0 || r1.NetTx == 0 {
		t.Errorf("net %v rx %d tx %d", r1.NetIfaces, r1.NetRx, r1.NetTx)
	}
	if !r1.DiskFound || r1.DiskDevice != "disk0" || r1.DiskWrite == 0 {
		t.Errorf("disk %q found %v w %d", r1.DiskDevice, r1.DiskFound, r1.DiskWrite)
	}
	if r1.CPUPercentDirect == nil || math.Abs(*r1.CPUPercentDirect-(100-98.26)) > 1e-9 {
		t.Errorf("cpu %v", r1.CPUPercentDirect)
	}
	if r1.UptimeSeconds < 86400 || r1.Load[0] <= 0 || r1.SwapTotal != 0 {
		t.Errorf("uptime %v load %v swap %d", r1.UptimeSeconds, r1.Load, r1.SwapTotal)
	}

	r2 := loadDarwin(t, "darwin-node.2.txt", t0.Add(2*time.Second))
	st := Derive(r1, r2)
	if st.CPUPercent == nil || st.MemUsed != r2.MemUsedDirect || st.MemAvailable != st.MemTotal-st.MemUsed {
		t.Errorf("cpu %v used %d avail %d", st.CPUPercent, st.MemUsed, st.MemAvailable)
	}
	if st.NetRxBps == nil || st.DiskWriteB == nil || *st.DiskWriteB < 0 {
		t.Errorf("rates rx %v w %v", st.NetRxBps, st.DiskWriteB)
	}
	if st.DiskBusy != nil {
		t.Errorf("macOS has no io ticks, busy should be nil, got %v", *st.DiskBusy)
	}
	// The first reading already has CPU (top's own 1 s sample).
	if first := Derive(nil, r1); first.CPUPercent == nil || first.NetRxBps != nil {
		t.Errorf("first reading: cpu %v rx %v", first.CPUPercent, first.NetRxBps)
	}
}

func TestParseDarwinOther(t *testing.T) {
	if _, err := ParseDarwin("==> unsupported\nLinux\n", time.Now(), ""); err == nil {
		t.Error("unsupported accepted")
	}
	if _, err := ParseDarwin("==> sysctl\nhw.ncpu: 4\n", time.Now(), ""); err == nil {
		t.Error("truncated output accepted")
	}
	r, err := ParseDarwin("==> sysctl\nhw.memsize: 8589934592\nhw.pagesize: 4096\nvm.swapusage: total = 2048.00M  used = 512.50M  free = 1535.50M  (encrypted)\n==> now\n1\n==> vmstat\n==> netstat\n", time.Now(), "")
	if err != nil {
		t.Fatal(err)
	}
	if r.SwapTotal != 2048<<20 || r.SwapFree != uint64(1535.5*(1<<20)) || r.DiskFound || r.CPUPercentDirect != nil {
		t.Errorf("swap %d/%d disk %v cpu %v", r.SwapTotal, r.SwapFree, r.DiskFound, r.CPUPercentDirect)
	}
}

func TestParseDiskutil(t *testing.T) {
	apfs := "   Part of Whole:             disk3\n   APFS Physical Store:       disk0s2\n"
	if got := ParseDiskutil(apfs); got != "disk0" {
		t.Errorf("APFS: %q", got)
	}
	if got := ParseDiskutil("   Part of Whole:             disk4\n"); got != "disk4" {
		t.Errorf("plain: %q", got)
	}
	if got := ParseDiskutil("Could not find disk\n"); got != "" {
		t.Errorf("none: %q", got)
	}
}

// Colima's VM mounts / from /dev/root, which names no diskstats row: the
// mount's major:minor finds it.
func TestLinuxDiskByMajMin(t *testing.T) {
	out := `==> stat
cpu  1 0 1 10 0 0 0 0 0 0
cpu0 1 0 1 10 0 0 0 0 0 0
==> meminfo
MemTotal: 2000000 kB
==> loadavg
0 0 0 1/1 1
==> uptime
10 10
==> netdev
==> diskstats
 253       0 vda 6809 1521 750225 225 1630 2947 1202404 635 0 300 900 0 0 0 0
 253       1 vda1 6367 952 726958 213 1589 2917 1202040 627 0 280 840 0 0 0 0
==> datadev
/dev/root
==> datamajmin
253:1
`
	r, err := ParseLinux(out, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if !r.DiskFound || r.DiskDevice != "vda1" || r.DiskWrite != 1202040*512 {
		t.Errorf("disk %q found %v w %d", r.DiskDevice, r.DiskFound, r.DiskWrite)
	}
}
