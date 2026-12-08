package tui

import (
	"fmt"
	"sort"
	"strings"

	"garage-tui/internal/poller"
	"garage-tui/internal/tui/screens"
)

// Event-log severities: the first rune of an event's text picks its
// colour in renderEventLog.
const (
	evErr  = "✖"
	evWarn = "▲"
	evOK   = "●"
)

// detectEvents compares the previous merged snapshot with the new one
// and describes what changed (PHASE_4 §4.5). Only changes are logged: a
// steady cluster produces no lines, so the log is worth reading.
// first is true for the first snapshot of a session.
func detectEvents(prev, cur poller.Snapshot, first bool, resyncGrowing, wasGrowing bool) []string {
	var ev []string
	add := func(sev, format string, args ...any) { ev = append(ev, sev+" "+fmt.Sprintf(format, args...)) }

	prevNode := map[string]poller.NodeResult{}
	for _, r := range prev.NodeResults {
		prevNode[r.Alias] = r
	}

	if first {
		up := 0
		for _, r := range cur.NodeResults {
			if r.Err == nil {
				up++
			}
		}
		add(evOK, "connected: %d of %d node(s) answering", up, len(cur.NodeResults))
	}

	// Admin API, per node and cluster-wide (only meaningful on polls
	// that asked; merged snapshots carry the last answer otherwise).
	if cur.StatusFetched {
		for _, r := range cur.NodeResults {
			p, seen := prevNode[r.Alias]
			switch {
			case r.Err != nil && (first || !seen || p.Err == nil):
				add(evErr, "%s unreachable: %s", r.Alias, rootCause(r.Err))
			case r.Err == nil && seen && p.Err != nil:
				add(evOK, "%s reachable again", r.Alias)
			}
		}
		switch {
		case cur.ClusterErr != nil && prev.ClusterErr == nil:
			add(evErr, "admin API not answering: %s", screens.TruncateErr(cur.ClusterErr, eventLogErrMax))
		case cur.ClusterErr == nil && prev.ClusterErr != nil && !first:
			add(evOK, "admin API answering again")
		}
		if cur.Health != nil && prev.Health != nil && cur.Health.Status != prev.Health.Status {
			sev := evWarn
			if cur.Health.Status == "healthy" {
				sev = evOK
			}
			add(sev, "cluster %s (was %s): %d/%d nodes, quorum %d/%d", cur.Health.Status, prev.Health.Status,
				cur.Health.ConnectedNodes, cur.Health.KnownNodes, cur.Health.PartitionsQuorum, cur.Health.Partitions)
		}
	}

	name := nodeName(cur)
	for _, r := range cur.NodeResults {
		p := prevNode[r.Alias]

		// Scrapes: report a failure once, and its recovery.
		if r.MetricsErr != nil && (first || p.MetricsErr == nil) {
			add(evErr, "%s: metrics scrape failed: %s", r.Alias, rootCause(r.MetricsErr))
		} else if r.MetricsErr == nil && p.MetricsErr != nil && r.Metrics != nil {
			add(evOK, "%s: metrics scrape working again", r.Alias)
		}
		if r.HostErr != nil && (first || p.HostErr == nil) {
			add(evWarn, "%s: host stats failed: %s", r.Alias, rootCause(r.HostErr))
		} else if r.HostErr == nil && p.HostErr != nil && r.Host != nil {
			add(evOK, "%s: host stats working again", r.Alias)
		}

		m := r.Metrics
		if m == nil {
			continue
		}
		pm := p.Metrics
		if m.Restarted {
			add(evWarn, "%s: Garage restarted (its counters went back to zero)", r.Alias)
		}

		// Garage's own view of each layout node.
		if pm != nil {
			was := map[string]bool{}
			for _, ln := range pm.LayoutNodes {
				was[ln.ID] = ln.Connected
			}
			for _, ln := range m.LayoutNodes {
				before, ok := was[ln.ID]
				switch {
				case ok && before && !ln.Connected:
					add(evErr, "Garage on %s lost its connection to %s", r.Alias, name(ln.ID))
				case ok && !before && ln.Connected:
					add(evOK, "Garage on %s reconnected to %s", r.Alias, name(ln.ID))
				}
			}
		}

		// Resync failures.
		failed, prevFailed := val(m.Blocks.ResyncErrored), 0.0
		if pm != nil {
			prevFailed = val(pm.Blocks.ResyncErrored)
		}
		if failed > 0 && (prevFailed == 0 || first) {
			add(evErr, "%s: %.0f block(s) failed to resync", r.Alias, failed)
		} else if failed == 0 && prevFailed > 0 {
			add(evOK, "%s: resync failures cleared", r.Alias)
		}

		// Disk space under 10 %.
		for _, v := range m.Disk {
			if v.TotalBytes <= 0 {
				continue
			}
			free := v.AvailBytes / v.TotalBytes
			prevFree := 1.0
			if pm != nil {
				for _, pv := range pm.Disk {
					if pv.Name == v.Name && pv.TotalBytes > 0 {
						prevFree = pv.AvailBytes / pv.TotalBytes
					}
				}
			}
			if free < 0.10 && (prevFree >= 0.10 || first) {
				add(evWarn, "%s: %s volume only %.0f%% free", r.Alias, v.Name, free*100)
			}
		}

		// The start of S3 errors per endpoint (not every poll of a burst).
		prevErr, prevErrTotal := map[string]float64{}, map[string]float64{}
		if pm != nil {
			for _, ep := range pm.S3.Endpoints {
				prevErr[ep.Name] = val(ep.ErrPerSec)
				prevErrTotal[ep.Name] = ep.Errors
			}
		}
		var eps []string
		for _, ep := range m.S3.Endpoints {
			if pm != nil && val(ep.ErrPerSec) > 0 && prevErr[ep.Name] == 0 {
				note := ""
				if prevErrTotal[ep.Name] == 0 {
					note = ", the first since Garage started"
				}
				eps = append(eps, fmt.Sprintf("%s %.2f/s%s", ep.Name, val(ep.ErrPerSec), note))
			}
		}
		sort.Strings(eps)
		if len(eps) > 0 {
			add(evWarn, "%s: S3 errors on %s", r.Alias, strings.Join(eps, "; "))
		}
	}

	if resyncGrowing && !wasGrowing {
		add(evWarn, "resync queue has been growing for a minute")
	} else if !resyncGrowing && wasGrowing {
		add(evOK, "resync queue no longer growing")
	}
	return ev
}

func val(p *float64) float64 {
	if p == nil {
		return 0
	}
	return *p
}

// nodeName maps a /metrics node ID (16 hex digits) to a host name.
func nodeName(snap poller.Snapshot) func(string) string {
	return func(id string) string {
		if snap.Status != nil {
			for _, n := range snap.Status.Nodes {
				if id != "" && strings.HasPrefix(n.ID, id) && n.Hostname != "" {
					return n.Hostname
				}
			}
		}
		if len(id) > 8 {
			return "node " + id[:8]
		}
		return "node " + id
	}
}

// rootCause keeps the end of a wrapped error, which says what went wrong.
func rootCause(err error) string {
	s := err.Error()
	if i := strings.LastIndex(s, ": "); i >= 0 && i+2 < len(s) && len(s)-i < 70 {
		tail := s[i+2:]
		if strings.Contains(s, "metrics token") || strings.Contains(s, "HTTP ") {
			return screens.TruncateErr(err, eventLogErrMax)
		}
		return tail
	}
	return screens.TruncateErr(err, eventLogErrMax)
}
