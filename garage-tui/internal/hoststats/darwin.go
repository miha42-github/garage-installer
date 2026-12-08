package hoststats

import (
	"bufio"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// macOS host stats (PHASE_4 §3.2, M6). Everything here works as an
// unprivileged user over SSH; findings in PHASE_4 §15:
//   - CPU: macOS exposes no cumulative CPU ticks without root, so the
//     busy % comes from top's second sample (1 s). ps %cpu misses kernel
//     time (it read 3 % while top read 11 %).
//   - Memory: Activity Monitor's / macmon's "used" from vm_stat.
//   - Disk I/O: ioreg's IOBlockStorageDriver statistics for the physical
//     disk under the data dir's APFS volume. No busy % (no io ticks).
//   - The script runs under the user's login shell, zsh on macOS: no globs.

// darwinScript prints each source after a "==> name" marker.
func darwinScript(dirExpr string) string {
	var b strings.Builder
	b.WriteString(`[ "$(uname -s)" = Darwin ] || { echo "==> unsupported"; uname -s; exit 0; }
echo "==> sysctl"; sysctl hw.memsize hw.pagesize hw.ncpu vm.loadavg kern.boottime vm.swapusage
echo "==> now"; date +%s
echo "==> vmstat"; vm_stat
echo "==> route"; route -n get default 2>/dev/null | awk '/interface:/{print $2}'
echo "==> netstat"; netstat -ibn
echo "==> ioreg"; ioreg -r -c IOBlockStorageDriver -l -w0 -d 2 | grep -E '"Statistics"|"BSD Name"'
`)
	fmt.Fprintf(&b, "D=%s; [ -d \"$D\" ] || D=\"$HOME\"\n", dirExpr)
	b.WriteString(`echo "==> datadev"; df -kP "$D" | awk 'NR==2{print $1}'
echo "==> cpu"; top -l 2 -n 0 -s 1 | grep 'CPU usage' | tail -1
`)
	return b.String()
}

// diskutilScript finds the physical disk under the data dir's volume
// (APFS volumes live on a synthesized container disk). Run once and
// cached: diskutil takes ~150 ms.
func diskutilScript(dirExpr string) string {
	return fmt.Sprintf("D=%s; [ -d \"$D\" ] || D=\"$HOME\"\n", dirExpr) +
		`diskutil info "$(df -kP "$D" | awk 'NR==2{print $1}')" | grep -E 'APFS Physical Store|Part of Whole'`
}

var diskPart = regexp.MustCompile(`^(disk[0-9]+)`)

// ParseDiskutil returns the whole physical disk ("disk0") from
// diskutilScript's output, preferring the APFS physical store.
func ParseDiskutil(out string) string {
	var store, whole string
	for _, l := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		v = strings.TrimSpace(v)
		if m := diskPart.FindString(v); m != "" {
			switch strings.TrimSpace(k) {
			case "APFS Physical Store":
				store = m
			case "Part of Whole":
				whole = m
			}
		}
	}
	if store != "" {
		return store
	}
	return whole
}

var (
	ioBytesRead  = regexp.MustCompile(`"Bytes \(Read\)"=([0-9]+)`)
	ioBytesWrite = regexp.MustCompile(`"Bytes \(Write\)"=([0-9]+)`)
	ioBSDName    = regexp.MustCompile(`"BSD Name" = "(disk[0-9]+)"`)
	topCPU       = regexp.MustCompile(`([0-9.]+)% idle`)
	swapField    = regexp.MustCompile(`(total|used|free) = ([0-9.]+)([KMGT])`)
	bootSec      = regexp.MustCompile(`sec = ([0-9]+)`)
)

// ParseDarwin reads darwinScript's output. disk is the whole physical
// disk ("disk0") holding the data dir, or "" when unknown.
func ParseDarwin(out string, at time.Time, disk string) (*Raw, error) {
	sections := splitSections(out)
	if u, ok := sections["unsupported"]; ok {
		os := "this platform"
		if len(u) > 0 {
			os = strings.TrimSpace(u[0])
		}
		return nil, ErrUnsupported{OS: os}
	}
	for _, need := range []string{"sysctl", "now", "vmstat", "netstat"} {
		if _, ok := sections[need]; !ok {
			return nil, fmt.Errorf("host stats: no %s in the output", need)
		}
	}
	r := &Raw{At: at, Platform: "darwin"}

	sys := map[string]string{}
	for _, l := range sections["sysctl"] {
		if k, v, ok := strings.Cut(l, ":"); ok {
			sys[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	r.MemTotal, _ = strconv.ParseUint(sys["hw.memsize"], 10, 64)
	if r.MemTotal == 0 {
		return nil, fmt.Errorf("host stats: no hw.memsize")
	}
	r.CPUs, _ = strconv.Atoi(sys["hw.ncpu"])
	page, _ := strconv.ParseUint(sys["hw.pagesize"], 10, 64)
	if f := strings.Fields(strings.Trim(sys["vm.loadavg"], "{} ")); len(f) >= 3 {
		for i := 0; i < 3; i++ {
			r.Load[i], _ = strconv.ParseFloat(f[i], 64)
		}
	}
	for _, m := range swapField.FindAllStringSubmatch(sys["vm.swapusage"], -1) {
		v := unitBytes(m[2], m[3])
		switch m[1] {
		case "total":
			r.SwapTotal = v
		case "free":
			r.SwapFree = v
		}
	}
	if l := sections["now"]; len(l) > 0 {
		now, _ := strconv.ParseFloat(strings.TrimSpace(l[0]), 64)
		if m := bootSec.FindStringSubmatch(sys["kern.boottime"]); m != nil {
			boot, _ := strconv.ParseFloat(m[1], 64)
			if now > boot {
				r.UptimeSeconds = now - boot
			}
		}
	}

	// Memory "used" as Activity Monitor and macmon count it:
	// active + inactive + wired + speculative + compressor - purgeable - file-backed.
	pages := map[string]uint64{}
	for _, l := range sections["vmstat"] {
		k, v, ok := strings.Cut(l, ":")
		if !ok {
			continue
		}
		if strings.Contains(k, "page size of") {
			continue
		}
		n, err := strconv.ParseUint(strings.TrimSuffix(strings.TrimSpace(v), "."), 10, 64)
		if err == nil {
			pages[strings.Trim(strings.TrimSpace(k), `"`)] = n
		}
	}
	if page == 0 {
		page = 4096
	}
	used := pages["Pages active"] + pages["Pages inactive"] + pages["Pages wired down"] +
		pages["Pages speculative"] + pages["Pages occupied by compressor"]
	used = sub(used, pages["Pages purgeable"]+pages["File-backed pages"])
	r.MemUsedDirect = min(used*page, r.MemTotal)
	r.HasMemUsed = true
	r.MemAvailable = r.MemTotal - r.MemUsedDirect

	// Network: the default-route interface's link-level row.
	for _, l := range sections["route"] {
		if s := strings.TrimSpace(l); s != "" {
			r.NetIfaces = append(r.NetIfaces, s)
		}
	}
	want := map[string]bool{}
	for _, n := range r.NetIfaces {
		want[n] = true
	}
	for _, l := range sections["netstat"] {
		f := strings.Fields(l)
		// Name Mtu Network [Address] Ipkts Ierrs Ibytes Opkts Oerrs Obytes Coll
		if len(f) < 10 || !want[f[0]] || !strings.HasPrefix(f[2], "<Link#") {
			continue
		}
		rx, err1 := strconv.ParseUint(f[len(f)-5], 10, 64)
		tx, err2 := strconv.ParseUint(f[len(f)-2], 10, 64)
		if err1 == nil && err2 == nil {
			r.NetRx += rx
			r.NetTx += tx
		}
	}

	// Disk I/O: each driver's Statistics line is followed by its media's
	// BSD name.
	if disk != "" {
		r.DiskDevice = disk
		var rd, wr uint64
		have := false
		for _, l := range sections["ioreg"] {
			if ioBytesRead.MatchString(l) {
				rd, wr, have = 0, 0, true
				if m := ioBytesRead.FindStringSubmatch(l); m != nil {
					rd, _ = strconv.ParseUint(m[1], 10, 64)
				}
				if m := ioBytesWrite.FindStringSubmatch(l); m != nil {
					wr, _ = strconv.ParseUint(m[1], 10, 64)
				}
				continue
			}
			if m := ioBSDName.FindStringSubmatch(l); m != nil && have {
				if m[1] == disk {
					r.DiskFound, r.DiskRead, r.DiskWrite = true, rd, wr
				}
				have = false
			}
		}
	}

	if l := sections["cpu"]; len(l) > 0 {
		if m := topCPU.FindStringSubmatch(l[0]); m != nil {
			idle, _ := strconv.ParseFloat(m[1], 64)
			busy := clamp(100 - idle)
			r.CPUPercentDirect = &busy
		}
	}
	return r, nil
}

func unitBytes(num, unit string) uint64 {
	v, _ := strconv.ParseFloat(num, 64)
	mult := map[string]float64{"K": 1 << 10, "M": 1 << 20, "G": 1 << 30, "T": 1 << 40}[unit]
	return uint64(v * mult)
}

// splitSections splits "==> name" marked output.
func splitSections(out string) map[string][]string {
	sections := map[string][]string{}
	cur := ""
	sc := bufio.NewScanner(strings.NewReader(out))
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if name, ok := strings.CutPrefix(line, "==> "); ok {
			cur = name
			sections[cur] = []string{}
			continue
		}
		if cur != "" {
			sections[cur] = append(sections[cur], line)
		}
	}
	return sections
}
