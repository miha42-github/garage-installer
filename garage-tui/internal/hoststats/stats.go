package hoststats

import (
	"context"
	"strings"
	"sync"
	"time"
)

// Stats is the digested host view for one node. As in metrics.NodeStats,
// nil means "nothing to report" (first reading, device not found, no
// container) and serialises as null, never as 0.
type Stats struct {
	At         time.Time `json:"at"`
	CPUs       int       `json:"cpus"`
	CPUPercent *float64  `json:"cpuPercent"` // all cores, 0–100

	// MemUsed follows htop: total - free - buffers - (cached + sreclaimable - shmem).
	MemTotal     uint64 `json:"memTotalBytes"`
	MemUsed      uint64 `json:"memUsedBytes"`
	MemAvailable uint64 `json:"memAvailableBytes"`
	SwapTotal    uint64 `json:"swapTotalBytes"`
	SwapUsed     uint64 `json:"swapUsedBytes"`

	Load          [3]float64 `json:"load"`
	UptimeSeconds float64    `json:"uptimeSeconds"`

	NetIfaces  []string `json:"netIfaces"`
	NetRxBps   *float64 `json:"netRxBytesPerSec"`
	NetTxBps   *float64 `json:"netTxBytesPerSec"`
	DiskDevice string   `json:"diskDevice,omitempty"`
	DiskReadB  *float64 `json:"diskReadBytesPerSec"`
	DiskWriteB *float64 `json:"diskWriteBytesPerSec"`
	DiskBusy   *float64 `json:"diskBusyPercent"`

	Container *ContainerStats `json:"container"`
}

// ContainerStats is the Garage container's cgroup.
type ContainerStats struct {
	// CPUPercent is of one core, like `docker stats` (200 = two cores busy).
	CPUPercent *float64 `json:"cpuPercent"`
	MemBytes   uint64   `json:"memBytes"`
	MemLimit   uint64   `json:"memLimitBytes"` // 0 = no limit
}

func ptr(v float64) *float64 { return &v }

// Derive digests cur, using prev (may be nil) for rates.
func Derive(prev, cur *Raw) Stats {
	st := Stats{
		At: cur.At, CPUs: cur.CPUs,
		MemTotal: cur.MemTotal, MemAvailable: cur.MemAvailable,
		SwapTotal: cur.SwapTotal, SwapUsed: sub(cur.SwapTotal, cur.SwapFree),
		Load: cur.Load, UptimeSeconds: cur.UptimeSeconds,
		NetIfaces: cur.NetIfaces, DiskDevice: cur.DiskDevice,
	}
	cached := sub(cur.Cached+cur.SReclaimable, cur.Shmem)
	st.MemUsed = sub(cur.MemTotal, cur.MemFree+cur.Buffers+cached)
	if st.NetIfaces == nil {
		st.NetIfaces = []string{}
	}
	if cur.HasContainer {
		st.Container = &ContainerStats{MemBytes: cur.ContainerMem, MemLimit: cur.ContainerMemMax}
	}

	if prev == nil || !cur.At.After(prev.At) || cur.UptimeSeconds < prev.UptimeSeconds {
		return st // first reading, or the host rebooted
	}
	dt := cur.At.Sub(prev.At).Seconds()
	if d := cur.CPUTotal - prev.CPUTotal; d > 0 {
		st.CPUPercent = ptr(clamp(100 * (d - (cur.CPUIdle - prev.CPUIdle)) / d))
	}
	if len(cur.NetIfaces) > 0 && strings.Join(cur.NetIfaces, ",") == strings.Join(prev.NetIfaces, ",") {
		st.NetRxBps = rate(prev.NetRx, cur.NetRx, dt)
		st.NetTxBps = rate(prev.NetTx, cur.NetTx, dt)
	}
	if cur.DiskFound && prev.DiskFound && cur.DiskDevice == prev.DiskDevice {
		st.DiskReadB = rate(prev.DiskRead, cur.DiskRead, dt)
		st.DiskWriteB = rate(prev.DiskWrite, cur.DiskWrite, dt)
		if b := rate(prev.DiskIOTicksMs, cur.DiskIOTicksMs, dt); b != nil {
			st.DiskBusy = ptr(clamp(*b / 10)) // ms busy per s → %
		}
	}
	if st.Container != nil && prev.HasContainer && cur.ContainerCPUUs >= prev.ContainerCPUUs {
		st.Container.CPUPercent = ptr(float64(cur.ContainerCPUUs-prev.ContainerCPUUs) / (dt * 1e4))
	}
	return st
}

func sub(a, b uint64) uint64 {
	if b > a {
		return 0
	}
	return a - b
}

// rate is nil when a counter went backwards (wrapped or reset).
func rate(prev, cur uint64, dt float64) *float64 {
	if cur < prev || dt <= 0 {
		return nil
	}
	return ptr(float64(cur-prev) / dt)
}

func clamp(p float64) float64 {
	if p < 0 {
		return 0
	}
	if p > 100 {
		return 100
	}
	return p
}

// Runner runs a shell command on the node; *sshexec.Client is one.
type Runner interface {
	Run(ctx context.Context, cmd string) ([]byte, error)
}

// Collector polls one node, remembering the previous reading for rates.
type Collector struct {
	Runner Runner
	// DockerCommand builds a docker invocation the way the node needs it
	// (DOCKER_HOST, absolute binary); sshexec.Client.DockerCommand.
	DockerCommand func(args string) string
	DataDir       string // Garage's data dir on the node ("" = $HOME)
	Container     string // container name, normally "garage"

	mu          sync.Mutex
	prev        *Raw
	containerID string
	idTried     time.Time
}

// Poll reads the host once and digests it.
func (c *Collector) Poll(ctx context.Context) (*Stats, error) {
	id := c.resolveContainer(ctx)
	out, err := c.Runner.Run(ctx, linuxScript(dirExpr(c.DataDir), id))
	if err != nil {
		return nil, err
	}
	cur, err := ParseLinux(string(out), time.Now())
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	prev := c.prev
	c.prev = cur
	if id != "" && !cur.HasContainer {
		c.containerID = "" // container recreated: look it up again
	}
	c.mu.Unlock()
	st := Derive(prev, cur)
	return &st, nil
}

// resolveContainer finds the container's full ID (needed for its cgroup
// path) once, retrying at most every 30 s while it isn't running.
func (c *Collector) resolveContainer(ctx context.Context) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.containerID != "" || c.DockerCommand == nil || time.Since(c.idTried) < 30*time.Second {
		return c.containerID
	}
	c.idTried = time.Now()
	name := c.Container
	if name == "" {
		name = "garage"
	}
	out, err := c.Runner.Run(ctx, c.DockerCommand("inspect -f '{{.Id}}' "+shellQuote(name)))
	if err == nil {
		id := strings.TrimSpace(string(out))
		if isHex(id) {
			c.containerID = id
		}
	}
	return c.containerID
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func isHex(s string) bool {
	if len(s) < 12 {
		return false
	}
	for _, r := range s {
		if !strings.ContainsRune("0123456789abcdef", r) {
			return false
		}
	}
	return true
}
