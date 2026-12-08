package screens

import (
	"errors"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"garage-tui/internal/hoststats"
	"garage-tui/internal/poller"
)

func TestHostLinesLabelled(t *testing.T) {
	linux := poller.NodeResult{Alias: "linux-node", Host: &hoststats.Stats{
		Platform: "linux", CPUs: 40, CPUPercent: f(1.5), MemUsed: 1 << 30, MemTotal: 64 << 30,
		DiskDevice: "sdb", DiskReadB: f(0), DiskWriteB: f(2048), DiskBusy: f(3),
		Container: &hoststats.ContainerStats{CPUPercent: f(0.2), MemBytes: 7 << 20},
	}}
	got := ansi.Strip(strings.Join(hostLines(linux), "\n"))
	for _, want := range []string{"host:", "CPU 1.5% of 40", "sdb r", "busy 3%", "container: CPU 0.2% of one core"} {
		if !strings.Contains(got, want) {
			t.Errorf("linux card missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "Mac:") || strings.Contains(got, "VM:") {
		t.Errorf("linux card has Mac/VM lines:\n%s", got)
	}

	mac := poller.NodeResult{Alias: "mac-node-1", Host: &hoststats.Stats{
		Platform: "darwin", CPUs: 16, CPUPercent: f(3), MemUsed: 27 << 30, MemTotal: 128 << 30, DiskDevice: "disk0",
		VM:        &hoststats.Stats{Platform: "linux", CPUs: 2, MemUsed: 176 << 20, MemTotal: 2 << 30, DiskDevice: "vda1", DiskBusy: f(0)},
		Container: &hoststats.ContainerStats{MemBytes: 4 << 20},
	}}
	got = ansi.Strip(strings.Join(hostLines(mac), "\n"))
	lines := strings.Split(got, "\n")
	if len(lines) != 3 || !strings.Contains(lines[0], "Mac:") || !strings.Contains(lines[1], "VM:") || !strings.Contains(lines[2], "container:") {
		t.Fatalf("mac card lines:\n%s", got)
	}
	if strings.Contains(lines[0], "busy") || !strings.Contains(lines[0], "of 16") || !strings.Contains(lines[1], "of 2") {
		t.Errorf("mac/VM figures wrong:\n%s", got)
	}

	mac.Host.VM, mac.Host.VMError = nil, "colima ssh: exit status 1"
	if got := ansi.Strip(strings.Join(hostLines(mac), "\n")); !strings.Contains(got, "VM:        unavailable: colima ssh") {
		t.Errorf("VM error not shown:\n%s", got)
	}
	if got := ansi.Strip(strings.Join(hostLines(poller.NodeResult{HostErr: errors.New("boom")}), "\n")); !strings.Contains(got, "host:      unavailable: boom") {
		t.Errorf("host error: %q", got)
	}
}
