package hoststats

import (
	"os"
	"strings"
	"testing"
	"time"
)

// testdata/linux-*.{1,2}.txt are two real readings ~2 s apart, taken by
// TestLiveHostStats with GARAGE_TUI_CAPTURE: linux-node (Garage data
// on sdb, home dir) and legacy-node-1 (legacy cluster, data on sdb).
func load(t *testing.T, name string, at time.Time) *Raw {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	r, err := ParseLinux(string(b), at)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestParseLinuxCaptures(t *testing.T) {
	cases := []struct {
		host, iface, disk string
		cpus              int
	}{
		{"node", "eno4", "sdb", 40},
		{"legacy", "eno3", "sdb", 32},
	}
	t0 := time.Unix(1000, 0)
	for _, c := range cases {
		a := load(t, "linux-"+c.host+".1.txt", t0)
		b := load(t, "linux-"+c.host+".2.txt", t0.Add(2*time.Second))
		if a.CPUs != c.cpus || len(a.NetIfaces) != 1 || a.NetIfaces[0] != c.iface || a.DiskDevice != c.disk || !a.DiskFound || !a.HasContainer {
			t.Errorf("%s: raw = %+v", c.host, a)
		}
		first := Derive(nil, a)
		if first.CPUPercent != nil || first.NetRxBps != nil || first.Container.CPUPercent != nil {
			t.Errorf("%s: first reading has rates", c.host)
		}
		st := Derive(a, b)
		if st.CPUPercent == nil || *st.CPUPercent < 0 || *st.CPUPercent > 100 {
			t.Errorf("%s: cpu = %v", c.host, deref(st.CPUPercent))
		}
		if st.NetRxBps == nil || st.NetTxBps == nil || st.DiskBusy == nil || st.Container == nil || st.Container.CPUPercent == nil {
			t.Errorf("%s: missing rates: %+v", c.host, st)
		}
		if st.MemUsed == 0 || st.MemUsed >= st.MemTotal || st.MemAvailable == 0 {
			t.Errorf("%s: mem used %d of %d", c.host, st.MemUsed, st.MemTotal)
		}
	}
}

// htop's "used" (what its Mem bar shows), not procps 4's total-available.
// legacy-node-1's htop showed 4.73G while free(1) said 9003 MiB used.
func TestMemUsedMatchesHtop(t *testing.T) {
	r := load(t, "linux-legacy.2.txt", time.Unix(1000, 0))
	got := float64(Derive(nil, r).MemUsed) / (1 << 30)
	if got < 4.65 || got > 4.80 {
		t.Errorf("mem used = %.2f GiB, htop showed 4.73G", got)
	}
}

func TestDeriveEdgeCases(t *testing.T) {
	t0 := time.Unix(1000, 0)
	a := load(t, "linux-node.1.txt", t0)
	b := load(t, "linux-node.2.txt", t0.Add(2*time.Second))

	rebooted := *b
	rebooted.UptimeSeconds = 5
	if st := Derive(a, &rebooted); st.CPUPercent != nil || st.NetRxBps != nil {
		t.Error("rates across a reboot")
	}
	moved := *b
	moved.DiskDevice = "sdz"
	if st := Derive(a, &moved); st.DiskBusy != nil {
		t.Error("disk rate across a device change")
	}
	noCtr := *b
	noCtr.HasContainer = false
	if st := Derive(a, &noCtr); st.Container != nil {
		t.Error("container stats without a container")
	}
}

func TestParseLinuxErrors(t *testing.T) {
	if _, err := ParseLinux("==> unsupported\nDarwin\n", time.Now()); err == nil || !strings.Contains(err.Error(), "Darwin") {
		t.Errorf("unsupported: %v", err)
	}
	if _, err := ParseLinux("==> stat\ncpu 1 2 3 4\n", time.Now()); err == nil {
		t.Error("partial output accepted")
	}
}

func TestScript(t *testing.T) {
	for in, want := range map[string]string{
		"":                      `"$HOME"`,
		"~/garage/data":         `"$HOME"/'garage/data'`,
		"$HOME/storage/g/data":  `"$HOME"/'storage/g/data'`,
		"/srv/garage it's/data": `'/srv/garage it'\''s/data'`,
	} {
		if got := dirExpr(in); got != want {
			t.Errorf("dirExpr(%q) = %s, want %s", in, got, want)
		}
	}
	if s := linuxScript(`"$HOME"`, "not-hex; rm -rf ~"); strings.Contains(s, "rm -rf") || strings.Contains(s, "cgroup") {
		t.Error("non-hex container ID embedded in the script")
	}
	id := strings.Repeat("ab", 32)
	if s := linuxScript(`"$HOME"`, id); !strings.Contains(s, "docker-"+id+".scope") {
		t.Error("container cgroup path missing")
	}
}
