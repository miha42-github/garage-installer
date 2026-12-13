package screens

import (
	"fmt"
	"math"
	"sort"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"garage-tui/internal/garage"
	"garage-tui/internal/poller"
	"garage-tui/internal/tui/filter"
	"garage-tui/internal/tui/meters"
	"garage-tui/internal/tui/style"
)

// ACTIVITY (docs/plans/PHASE_4_GARAGE_INSTALLER.md §4.3): htop's process table, for
// Garage. Four tables, each sortable, filterable and pausable.

// Column describes one table column. Key is what the filter and sort use.
type Column struct {
	Key, Title string
	Kind       filter.Kind
	Width      int
	Count      bool // integer count rather than a rate
}

// ActRow is one row; ID keeps it stable across polls (for pausing).
type ActRow struct {
	ID    string
	Cells filter.Row
}

// Table is one ACTIVITY table built from a snapshot.
type Table struct {
	Name    string
	Columns []Column
	Rows    []ActRow
	Sort    string // default sort column
	Note    string // shown under the table, e.g. what a number means
}

// Kinds maps column keys to kinds, for filter.Validate.
func (t Table) Kinds() map[string]filter.Kind {
	k := map[string]filter.Kind{}
	for _, c := range t.Columns {
		k[c.Key] = c.Kind
	}
	return k
}

// Table indexes.
const (
	TableS3 = iota
	TableRPC
	TableGarage
	TableBuckets
	NumTables
)

var tableNames = [NumTables]string{"S3", "RPC", "TABLES", "BUCKETS"}

// BuildTables derives the four tables. baseline holds each bucket's
// objects/bytes when first seen this session, for the Δ columns.
func BuildTables(snap poller.Snapshot, baseline map[string]garage.BucketInfo) [NumTables]Table {
	return [NumTables]Table{s3Table(snap), rpcTable(snap), garageTable(snap), bucketTable(snap, baseline)}
}

func s3Table(snap poller.Snapshot) Table {
	type acc struct{ req, errs, total, errTotal, p50, p95 agg }
	byEP := map[string]*acc{}
	var order []string
	for _, r := range snap.NodeResults {
		if r.Metrics == nil {
			continue
		}
		for _, ep := range r.Metrics.S3.Endpoints {
			a, ok := byEP[ep.Name]
			if !ok {
				a = &acc{}
				byEP[ep.Name] = a
				order = append(order, ep.Name)
			}
			a.req.add(ep.ReqPerSec)
			a.errs.add(ep.ErrPerSec)
			a.total.add(&ep.Total)
			a.errTotal.add(&ep.Errors)
			a.p50.max(ep.P50)
			a.p95.max(ep.P95)
		}
	}
	t := Table{Name: "S3", Sort: "req", Columns: []Column{
		{Key: "endpoint", Title: "ENDPOINT", Kind: filter.Text, Width: 26},
		{Key: "req", Title: "REQ/S", Kind: filter.Number, Width: 8},
		{Key: "total", Title: "TOTAL", Kind: filter.Number, Width: 9, Count: true},
		{Key: "p50", Title: "p50", Kind: filter.Duration, Width: 9},
		{Key: "p95", Title: "p95", Kind: filter.Duration, Width: 9},
		{Key: "err", Title: "ERR/S", Kind: filter.Number, Width: 8},
		{Key: "errors", Title: "ERRORS", Kind: filter.Number, Width: 8, Count: true},
	}, Note: "totals since Garage started · p50/p95 over the last poll, worst node, ~bucket resolution"}
	for _, name := range order {
		a := byEP[name]
		t.Rows = append(t.Rows, ActRow{ID: name, Cells: filter.Row{
			"endpoint": filter.T(name), "req": filter.N(filter.Number, a.req.get()), "total": filter.N(filter.Number, a.total.get()),
			"p50": filter.N(filter.Duration, a.p50.get()), "p95": filter.N(filter.Duration, a.p95.get()),
			"err": filter.N(filter.Number, a.errs.get()), "errors": filter.N(filter.Number, a.errTotal.get()),
		}})
	}
	return t
}

// nodeNames maps the 16-hex-digit node IDs /metrics uses to host names,
// via the admin API's full IDs (PHASE_4 §12 finding 1).
func nodeNames(snap poller.Snapshot) func(id string) string {
	return func(id string) string {
		if snap.Status != nil && id != "" {
			for _, n := range snap.Status.Nodes {
				if strings.HasPrefix(n.ID, id) && n.Hostname != "" {
					return n.Hostname
				}
			}
		}
		if len(id) > 8 {
			return id[:8] + "…"
		}
		return id
	}
}

func rpcTable(snap poller.Snapshot) Table {
	name := nodeNames(snap)
	t := Table{Name: "RPC", Sort: "req", Columns: []Column{
		{Key: "from", Title: "FROM", Kind: filter.Text, Width: 16},
		{Key: "to", Title: "TO", Kind: filter.Text, Width: 16},
		{Key: "req", Title: "REQ/S", Kind: filter.Number, Width: 8},
		{Key: "total", Title: "TOTAL", Kind: filter.Number, Width: 10, Count: true},
		{Key: "p95", Title: "p95", Kind: filter.Duration, Width: 9},
		{Key: "timeouts", Title: "TIMEOUT/S", Kind: filter.Number, Width: 10},
	}, Note: "Garage's own RPCs between nodes, as each node reports them"}
	seen := map[string]bool{}
	for _, r := range snap.NodeResults {
		if r.Metrics == nil {
			continue
		}
		for _, p := range r.Metrics.RPC {
			id := p.From + ">" + p.To
			if seen[id] {
				continue
			}
			seen[id] = true
			total := p.Total
			t.Rows = append(t.Rows, ActRow{ID: id, Cells: filter.Row{
				"from": filter.T(name(p.From)), "to": filter.T(name(p.To)),
				"req": filter.N(filter.Number, p.ReqPerSec), "total": filter.N(filter.Number, &total),
				"p95": filter.N(filter.Duration, p.P95), "timeouts": filter.N(filter.Number, p.TimeoutsPerSec),
			}})
		}
	}
	return t
}

func garageTable(snap poller.Snapshot) Table {
	type acc struct{ items, get, put, ins, gc, merkle agg }
	byName := map[string]*acc{}
	var order []string
	for _, r := range snap.NodeResults {
		if r.Metrics == nil {
			continue
		}
		for _, tb := range r.Metrics.Tables {
			a, ok := byName[tb.Name]
			if !ok {
				a = &acc{}
				byName[tb.Name] = a
				order = append(order, tb.Name)
			}
			a.items.max(tb.Items)
			a.get.add(tb.GetPerSec)
			a.put.add(tb.PutPerSec)
			a.ins.max(tb.InsertQueue)
			a.gc.max(tb.GCQueue)
			a.merkle.max(tb.MerkleQueue)
		}
	}
	t := Table{Name: "TABLES", Sort: "items", Columns: []Column{
		{Key: "table", Title: "TABLE", Kind: filter.Text, Width: 22},
		{Key: "items", Title: "ITEMS", Kind: filter.Number, Width: 9, Count: true},
		{Key: "get", Title: "GET/S", Kind: filter.Number, Width: 8},
		{Key: "put", Title: "PUT/S", Kind: filter.Number, Width: 8},
		{Key: "insert", Title: "INSERT Q", Kind: filter.Number, Width: 9, Count: true},
		{Key: "gc", Title: "GC Q", Kind: filter.Number, Width: 7, Count: true},
		{Key: "merkle", Title: "MERKLE Q", Kind: filter.Number, Width: 9, Count: true},
	}, Note: "Garage's metadata tables: items on the fullest node, rates summed, queues on the busiest"}
	for _, n := range order {
		a := byName[n]
		t.Rows = append(t.Rows, ActRow{ID: n, Cells: filter.Row{
			"table": filter.T(n), "items": filter.N(filter.Number, a.items.get()),
			"get": filter.N(filter.Number, a.get.get()), "put": filter.N(filter.Number, a.put.get()),
			"insert": filter.N(filter.Number, a.ins.get()), "gc": filter.N(filter.Number, a.gc.get()),
			"merkle": filter.N(filter.Number, a.merkle.get()),
		}})
	}
	return t
}

func bucketTable(snap poller.Snapshot, baseline map[string]garage.BucketInfo) Table {
	t := Table{Name: "BUCKETS", Sort: "size", Columns: []Column{
		{Key: "bucket", Title: "BUCKET", Kind: filter.Text, Width: 26},
		{Key: "objects", Title: "OBJECTS", Kind: filter.Number, Width: 9, Count: true},
		{Key: "size", Title: "SIZE", Kind: filter.Bytes, Width: 9},
		{Key: "dobjects", Title: "Δ OBJ", Kind: filter.Number, Width: 8, Count: true},
		{Key: "dsize", Title: "Δ SIZE", Kind: filter.Bytes, Width: 9},
		{Key: "uploads", Title: "UPLOADS", Kind: filter.Number, Width: 8, Count: true},
	}, Note: "refreshed every 15 s · Δ since this view started · uploads = unfinished"}
	for _, b := range snap.Buckets {
		row := filter.Row{"bucket": filter.T(b.DisplayName())}
		if info, ok := snap.BucketInfo[b.ID]; ok {
			objs, size := float64(info.Objects), float64(info.Bytes)
			up := float64(info.UnfinishedUploads + info.UnfinishedMultipartUploads)
			row["objects"], row["size"], row["uploads"] = filter.N(filter.Number, &objs), filter.N(filter.Bytes, &size), filter.N(filter.Number, &up)
			if base, ok := baseline[b.ID]; ok {
				do, ds := float64(info.Objects-base.Objects), float64(info.Bytes-base.Bytes)
				row["dobjects"], row["dsize"] = filter.N(filter.Number, &do), filter.N(filter.Bytes, &ds)
			}
		}
		for _, c := range t.Columns {
			if _, ok := row[c.Key]; !ok {
				row[c.Key] = filter.Field{Kind: c.Kind}
			}
		}
		t.Rows = append(t.Rows, ActRow{ID: b.ID, Cells: row})
	}
	return t
}

// --- state and keys ---

type tableState struct {
	sort    string
	asc     bool
	raw     string // filter text
	parsed  filter.Filter
	off     bool   // `f`: filter kept but not applied
	err     string // why the filter text isn't usable
	order   []string
	ordered bool // order captured (paused)
}

// ActivityState is the ACTIVITY tab's UI state; a value type so the
// Bubble Tea model can copy it freely.
type ActivityState struct {
	Table   int
	Editing bool
	Paused  bool
	editor  filter.Editor
	tables  [NumTables]tableState
}

// ActivityHint is the footer key help.
func (s ActivityState) Hint() string {
	if s.Editing {
		return "filter: [enter] apply  [esc] clear  ,=or space=and !=not key:>value"
	}
	pause := "pause"
	if s.Paused {
		pause = "resume"
	}
	return "[ [ ] ] table  [s/S] sort  [/] filter  [f] on/off  [space] " + pause
}

// HandleKey handles a key on the ACTIVITY tab. handled=false lets the
// caller treat it as a normal key (tab switching, esc to the menu…).
func (s ActivityState) HandleKey(k tea.KeyPressMsg, tables [NumTables]Table) (ActivityState, bool) {
	ts := &s.tables[s.Table]
	if s.Editing {
		switch s.editor.HandleKey(k) {
		case filter.Submitted:
			s.Editing = false
			s.setFilter(s.editor.Value(), tables[s.Table])
		case filter.Cancelled:
			s.Editing = false
			s.setFilter("", tables[s.Table])
		}
		return s, true
	}
	t := tables[s.Table]
	switch k.String() {
	case "]":
		s.Table = (s.Table + 1) % NumTables
	case "[":
		s.Table = (s.Table + NumTables - 1) % NumTables
	case "s", "S":
		if k.String() == "S" {
			ts.asc = !ts.asc
			if s.Paused {
				s.capture(s.Table, tables)
			}
			return s, true
		}
		cur := ts.sort
		if cur == "" {
			cur = t.Sort
		}
		for i, c := range t.Columns {
			if c.Key == cur {
				ts.sort = t.Columns[(i+1)%len(t.Columns)].Key
				ts.asc = t.Columns[(i+1)%len(t.Columns)].Kind == filter.Text
				break
			}
		}
		if s.Paused {
			s.capture(s.Table, tables) // a new sort while paused re-freezes in that order
		}
	case "/":
		s.Editing = true
		s.editor = filter.NewEditor(ts.raw)
	case "f":
		ts.off = !ts.off
	case "space", " ":
		s.Paused = !s.Paused
		for i := range s.tables {
			s.tables[i].ordered = false
			if s.Paused {
				s.capture(i, tables)
			}
		}
	default:
		return s, false
	}
	return s, true
}

func (s *ActivityState) setFilter(raw string, t Table) {
	ts := &s.tables[s.Table]
	ts.raw, ts.err, ts.off = strings.TrimSpace(raw), "", false
	f, err := filter.Parse(ts.raw)
	if err == nil {
		err = f.Validate(t.Kinds())
	}
	if err != nil {
		ts.err, ts.parsed = err.Error(), filter.Filter{}
		return
	}
	ts.parsed = f
}

// sorted returns table i's rows in its current sort order.
func (s ActivityState) sorted(i int, t Table) []ActRow {
	ts := s.tables[i]
	key := ts.sort
	if key == "" {
		key = t.Sort
	}
	all := append([]ActRow(nil), t.Rows...)
	sort.SliceStable(all, func(a, b int) bool { return less(all[a].Cells[key], all[b].Cells[key], ts.asc) })
	return all
}

// capture freezes table i's current row order (Space, macmon-style):
// values keep updating, rows stay put, new rows wait until resume.
func (s *ActivityState) capture(i int, tables [NumTables]Table) {
	ts := &s.tables[i]
	ts.order, ts.ordered = nil, true
	for _, r := range s.sorted(i, tables[i]) {
		ts.order = append(ts.order, r.ID)
	}
}

// Prepare sorts, filters and (when paused) re-orders the active table
// for rendering. It doesn't change s.
func (s ActivityState) Prepare(tables [NumTables]Table) (rows []ActRow, hidden, waiting int) {
	ts := s.tables[s.Table]
	all := s.sorted(s.Table, tables[s.Table])
	if s.Paused && ts.ordered {
		byID := map[string]ActRow{}
		for _, r := range all {
			byID[r.ID] = r
		}
		var kept []ActRow
		for _, id := range ts.order {
			if r, ok := byID[id]; ok {
				kept = append(kept, r)
				delete(byID, id)
			}
		}
		waiting = len(byID)
		all = kept
	}
	for _, r := range all {
		if ts.off || ts.parsed.Match(r.Cells) {
			rows = append(rows, r)
		} else {
			hidden++
		}
	}
	return rows, hidden, waiting
}

// less orders two cells; unknown values always sort last.
func less(a, b filter.Field, asc bool) bool {
	if a.Kind == filter.Text {
		if asc {
			return strings.ToLower(a.Text) < strings.ToLower(b.Text)
		}
		return strings.ToLower(a.Text) > strings.ToLower(b.Text)
	}
	if !a.Known || !b.Known {
		return a.Known && !b.Known
	}
	if asc {
		return a.Num < b.Num
	}
	return a.Num > b.Num
}

// Activity renders the active table: table switcher, filter line,
// header, up to maxRows rows, and a note.
func Activity(width, maxRows int, s ActivityState, tables [NumTables]Table, rows []ActRow, hidden, waiting int) string {
	t, ts := tables[s.Table], s.tables[s.Table]
	iw := width - 8 // panel border + padding, as other panels

	var tabs []string
	for i, n := range tableNames {
		if i == s.Table {
			tabs = append(tabs, style.Active.Render("["+n+"]"))
		} else {
			tabs = append(tabs, style.Dim.Render(" "+n+" "))
		}
	}
	top := strings.Join(tabs, " ")
	if s.Paused {
		top += "   " + style.Warn.Render("⏸ paused")
		if waiting > 0 {
			top += style.Dim.Render(fmt.Sprintf(" (%d new waiting)", waiting))
		}
	}

	var fl string
	switch {
	case s.Editing:
		fl = style.Active.Render("/ ") + s.editor.View(func(c string) string { return lipgloss.NewStyle().Reverse(true).Render(c) })
	case ts.err != "":
		fl = style.Err.Render("/ " + ts.raw + "  ✖ " + ts.err)
	case ts.raw != "" && ts.off:
		fl = style.Dim.Render("/ " + ts.raw + "  (off: f to apply)")
	case ts.raw != "":
		fl = style.Active.Render("/ "+ts.raw) + style.Dim.Render(fmt.Sprintf("  %d of %d", len(rows), len(rows)+hidden))
	default:
		fl = style.Dim.Render("/ to filter, e.g. " + example(s.Table))
	}

	sortKey := ts.sort
	if sortKey == "" {
		sortKey = t.Sort
	}
	var hdr strings.Builder
	for i, c := range t.Columns {
		title := c.Title
		if c.Key == sortKey {
			title += map[bool]string{true: "▲", false: "▼"}[ts.asc]
		}
		hdr.WriteString(cell(title, c.Width, i > 0))
	}
	lines := []string{fitLine(iw, top), fitLine(iw, fl), style.Title.Render(fitLine(iw, hdr.String()))}

	// The body is always maxRows+1 lines, whatever the data: a panel
	// that changes height between frames leaves stale lines behind in
	// Bubble Tea's renderer (the same issue clearScreenCmd works around
	// on tab switches).
	body := 0
	if len(t.Rows) == 0 {
		lines = append(lines, style.Dim.Render(fitLine(iw, "  no data yet")))
		body++
	}
	for i, r := range rows {
		if i >= maxRows {
			lines = append(lines, style.Dim.Render(fitLine(iw, fmt.Sprintf("  … %d more (filter with /)", len(rows)-maxRows))))
			body++
			break
		}
		var b strings.Builder
		for j, c := range t.Columns {
			b.WriteString(cell(format(r.Cells[c.Key], c), c.Width, j > 0))
		}
		lines = append(lines, style.Text.Render(fitLine(iw, b.String())))
		body++
	}
	for ; body < maxRows+1; body++ {
		lines = append(lines, strings.Repeat(" ", max(iw, 0)))
	}
	lines = append(lines, style.Dim.Render(fitLine(iw, t.Note)))
	return style.Panel.Width(width - 4).Render(strings.Join(lines, "\n"))
}

func example(table int) string {
	return [...]string{"endpoint:Put p95:>10ms", "to:legacy2 p95:>5ms", "items:>0 !table:k2v", "size:>1g, dobjects:>0"}[table]
}

func cell(s string, w int, right bool) string {
	r := []rune(s)
	if len(r) > w-1 {
		s = string(r[:w-2]) + "…"
	}
	if right {
		return fmt.Sprintf("%*s", w, s)
	}
	return fmt.Sprintf("%-*s", w, s)
}

func format(f filter.Field, c Column) string {
	if f.Kind == filter.Text {
		return f.Text
	}
	if !f.Known {
		return "–"
	}
	switch c.Kind {
	case filter.Duration:
		return "~" + ms(f.Num)
	case filter.Bytes:
		if f.Num < 0 {
			return "-" + meters.Bytes(-f.Num)
		}
		return meters.Bytes(f.Num)
	}
	if c.Count {
		return fmt.Sprintf("%.0f", math.Round(f.Num))
	}
	return rate(f.Num)
}
