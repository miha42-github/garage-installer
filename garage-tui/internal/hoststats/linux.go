// Package hoststats collects what Garage's /metrics can't tell us: the
// host's CPU, memory, load, network and disk I/O, and the Garage
// container's CPU and memory (docs/plans/PHASE_4_GARAGE_INSTALLER.md §3.2). Each poll
// is one SSH exec reading /proc and the container's cgroup files: no
// sudo, nothing installed, nothing written on the node.
package hoststats

import (
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"

	"garage-tui/internal/sshexec"
)

// Raw is one reading. Counters are cumulative; Derive turns two readings
// into rates.
type Raw struct {
	At       time.Time
	Platform string // "linux" | "darwin"

	// macOS has no cumulative CPU ticks or Linux-style memory fields:
	// its reading carries the busy % and "used" memory directly.
	CPUPercentDirect *float64
	MemUsedDirect    uint64
	HasMemUsed       bool

	CPUTotal, CPUIdle float64 // jiffies; idle includes iowait
	CPUs              int

	MemTotal, MemFree, MemAvailable, Buffers, Cached, SReclaimable, Shmem uint64 // bytes
	SwapTotal, SwapFree                                                   uint64

	Load          [3]float64
	UptimeSeconds float64

	NetIfaces       []string // the default-route interfaces counted
	NetRx, NetTx    uint64   // bytes
	DiskDevice      string   // the block device holding Garage's data dir
	DiskFound       bool
	DiskRead        uint64 // bytes
	DiskWrite       uint64 // bytes
	DiskIOTicksMs   uint64 // time the device was busy (Linux only)
	HasContainer    bool
	ContainerCPUUs  uint64 // cgroup cpu.stat usage_usec
	ContainerMem    uint64 // cgroup memory.current
	ContainerMemMax uint64 // 0 = no limit
}

// linuxScript prints each source after a "==> name" marker. dirExpr is a
// shell expression for Garage's data dir; containerID the container's
// full ID (hex, so safe to embed), or "" when unknown.
func linuxScript(dirExpr, containerID string) string {
	var b strings.Builder
	b.WriteString(`[ "$(uname -s)" = Linux ] || { echo "==> unsupported"; uname -s; exit 0; }
echo "==> stat"; cat /proc/stat
echo "==> meminfo"; cat /proc/meminfo
echo "==> loadavg"; cat /proc/loadavg
echo "==> uptime"; cat /proc/uptime
echo "==> route"; awk '$2=="00000000"{print $1}' /proc/net/route
echo "==> netdev"; cat /proc/net/dev
echo "==> diskstats"; cat /proc/diskstats
`)
	fmt.Fprintf(&b, "D=%s; [ -d \"$D\" ] || D=\"$HOME\"\n", dirExpr)
	b.WriteString(`echo "==> datadev"; readlink -f "$(df -P "$D" | awk 'NR==2{print $1}')"
echo "==> datamajmin"; mountpoint -d "$(df -P "$D" | awk 'NR==2{print $6}')" 2>/dev/null
`)
	if isHex(containerID) {
		fmt.Fprintf(&b, `for c in /sys/fs/cgroup/system.slice/docker-%[1]s.scope /sys/fs/cgroup/docker/%[1]s; do
  if [ -r "$c/cpu.stat" ]; then echo "==> cgroup"; grep '^usage_usec ' "$c/cpu.stat"; echo "memory.current $(cat "$c/memory.current")"; echo "memory.max $(cat "$c/memory.max")"; break; fi
done
`, containerID)
	}
	return b.String()
}

// dirExpr turns a configured data dir into a shell expression, keeping a
// leading ~ or $HOME expandable and quoting the rest.
func dirExpr(dir string) string {
	switch {
	case dir == "":
		return `"$HOME"`
	case dir == "~" || dir == "$HOME":
		return `"$HOME"`
	case strings.HasPrefix(dir, "~/"):
		return `"$HOME"/` + sshexec.ShellQuote(dir[2:])
	case strings.HasPrefix(dir, "$HOME/"):
		return `"$HOME"/` + sshexec.ShellQuote(dir[6:])
	}
	return sshexec.ShellQuote(dir)
}

// ErrUnsupported is returned for non-Linux nodes (macOS comes in M6).
type ErrUnsupported struct{ OS string }

func (e ErrUnsupported) Error() string {
	return fmt.Sprintf("host stats aren't supported on %s yet", e.OS)
}

// ParseLinux reads linuxScript's output.
func ParseLinux(out string, at time.Time) (*Raw, error) {
	sections := splitSections(out)
	if u, ok := sections["unsupported"]; ok {
		os := "this platform"
		if len(u) > 0 {
			os = strings.TrimSpace(u[0])
		}
		return nil, ErrUnsupported{OS: os}
	}
	for _, need := range []string{"stat", "meminfo", "loadavg", "uptime", "netdev", "diskstats"} {
		if _, ok := sections[need]; !ok {
			return nil, fmt.Errorf("host stats: no %s in the output", need)
		}
	}
	r := &Raw{At: at, Platform: "linux"}

	for _, l := range sections["stat"] {
		f := strings.Fields(l)
		if len(f) == 0 {
			continue
		}
		if f[0] == "cpu" {
			// user nice system idle iowait irq softirq steal guest guest_nice.
			// guest time is already inside user/nice, so stop at steal.
			for i := 1; i < len(f) && i <= 8; i++ {
				v, _ := strconv.ParseFloat(f[i], 64)
				r.CPUTotal += v
				if i == 4 || i == 5 {
					r.CPUIdle += v
				}
			}
		} else if strings.HasPrefix(f[0], "cpu") {
			r.CPUs++
		}
	}

	mem := map[string]*uint64{
		"MemTotal": &r.MemTotal, "MemFree": &r.MemFree, "MemAvailable": &r.MemAvailable,
		"Buffers": &r.Buffers, "Cached": &r.Cached, "SReclaimable": &r.SReclaimable,
		"Shmem": &r.Shmem, "SwapTotal": &r.SwapTotal, "SwapFree": &r.SwapFree,
	}
	for _, l := range sections["meminfo"] {
		f := strings.Fields(l)
		if len(f) < 2 {
			continue
		}
		if p, ok := mem[strings.TrimSuffix(f[0], ":")]; ok {
			v, _ := strconv.ParseUint(f[1], 10, 64)
			*p = v * 1024
		}
	}
	if r.MemTotal == 0 {
		return nil, fmt.Errorf("host stats: no MemTotal in meminfo")
	}

	if l := sections["loadavg"]; len(l) > 0 {
		f := strings.Fields(l[0])
		for i := 0; i < 3 && i < len(f); i++ {
			r.Load[i], _ = strconv.ParseFloat(f[i], 64)
		}
	}
	if l := sections["uptime"]; len(l) > 0 {
		if f := strings.Fields(l[0]); len(f) > 0 {
			r.UptimeSeconds, _ = strconv.ParseFloat(f[0], 64)
		}
	}

	// Count only the default-route interfaces: the physical link. Docker
	// bridges, veths and VPN tunnels would double-count the same bytes.
	want := map[string]bool{}
	for _, l := range sections["route"] {
		if s := strings.TrimSpace(l); s != "" && !want[s] {
			want[s] = true
			r.NetIfaces = append(r.NetIfaces, s)
		}
	}
	for _, l := range sections["netdev"] {
		name, rest, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		if !want[strings.TrimSpace(name)] {
			continue
		}
		f := strings.Fields(rest)
		if len(f) >= 9 {
			rx, _ := strconv.ParseUint(f[0], 10, 64)
			tx, _ := strconv.ParseUint(f[8], 10, 64)
			r.NetRx += rx
			r.NetTx += tx
		}
	}

	if l := sections["datadev"]; len(l) > 0 && strings.HasPrefix(strings.TrimSpace(l[0]), "/dev/") {
		r.DiskDevice = path.Base(strings.TrimSpace(l[0]))
	}
	// "/dev/root" (common in VMs, e.g. Colima's) isn't a symlink and
	// names no diskstats row: fall back to the mount's major:minor.
	majmin := ""
	if l := sections["datamajmin"]; len(l) > 0 {
		majmin = strings.TrimSpace(l[0])
	}
	for _, l := range sections["diskstats"] {
		f := strings.Fields(l)
		if len(f) < 13 || f[2] != r.DiskDevice {
			continue
		}
		majmin = "" // matched by name
	}
	for _, l := range sections["diskstats"] {
		f := strings.Fields(l)
		if len(f) >= 13 && majmin != "" && f[0]+":"+f[1] == majmin {
			r.DiskDevice = f[2]
		}
		if len(f) < 13 || f[2] != r.DiskDevice {
			continue
		}
		rs, _ := strconv.ParseUint(f[5], 10, 64)
		ws, _ := strconv.ParseUint(f[9], 10, 64)
		ticks, _ := strconv.ParseUint(f[12], 10, 64)
		r.DiskRead, r.DiskWrite, r.DiskIOTicksMs = rs*512, ws*512, ticks
		r.DiskFound = true
	}

	if cg, ok := sections["cgroup"]; ok {
		for _, l := range cg {
			f := strings.Fields(l)
			if len(f) != 2 {
				continue
			}
			switch f[0] {
			case "usage_usec":
				r.ContainerCPUUs, _ = strconv.ParseUint(f[1], 10, 64)
				r.HasContainer = true
			case "memory.current":
				r.ContainerMem, _ = strconv.ParseUint(f[1], 10, 64)
			case "memory.max":
				r.ContainerMemMax, _ = strconv.ParseUint(f[1], 10, 64) // "max" → 0
			}
		}
	}
	return r, nil
}
