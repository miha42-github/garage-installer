// Package metrics reads Garage's Prometheus /metrics endpoint: a small
// text-format parser, plus rates and histogram quantiles computed from
// two scrapes (docs/plans/PHASE_4_GARAGE_INSTALLER.md §3.1). It avoids the
// Prometheus client libraries on purpose: we need only the text format
// and a handful of helpers.
package metrics

import (
	"bufio"
	"fmt"
	"io"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Labels is one series' label set.
type Labels map[string]string

// Series is one line of the exposition: name{labels} value.
type Series struct {
	Name   string // the full line name, e.g. api_s3_request_duration_bucket
	Labels Labels
	Value  float64
}

// Family groups a metric's series under its # TYPE name. A histogram's
// _bucket, _sum and _count lines all belong to one family.
type Family struct {
	Name   string
	Help   string
	Type   string // counter, gauge, histogram, summary, untyped
	Series []Series
}

// Sample is one scrape.
type Sample struct {
	At       time.Time
	Families map[string]*Family
}

// Parse reads the Prometheus text exposition format.
func Parse(r io.Reader, at time.Time) (*Sample, error) {
	s := &Sample{At: at, Families: map[string]*Family{}}
	family := func(name string) *Family {
		f, ok := s.Families[name]
		if !ok {
			f = &Family{Name: name, Type: "untyped"}
			s.Families[name] = f
		}
		return f
	}
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") {
			fields := strings.SplitN(line, " ", 4)
			if len(fields) >= 3 && (fields[1] == "HELP" || fields[1] == "TYPE") {
				f := family(fields[2])
				rest := ""
				if len(fields) == 4 {
					rest = fields[3]
				}
				if fields[1] == "HELP" {
					f.Help = rest
				} else {
					f.Type = rest
				}
			}
			continue
		}
		se, err := parseSeries(line)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", n, err)
		}
		f := family(familyName(s, se.Name))
		f.Series = append(f.Series, se)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return s, nil
}

// familyName maps a histogram/summary sub-series back to its family,
// but only when that family was declared as one, so a gauge that
// happens to end in _count keeps its own name.
func familyName(s *Sample, name string) string {
	for _, suf := range []string{"_bucket", "_sum", "_count"} {
		if base, ok := strings.CutSuffix(name, suf); ok {
			if f, ok := s.Families[base]; ok && (f.Type == "histogram" || f.Type == "summary") {
				return base
			}
		}
	}
	return name
}

func parseSeries(line string) (Series, error) {
	se := Series{Labels: Labels{}}
	i := strings.IndexAny(line, "{ ")
	if i <= 0 {
		return se, fmt.Errorf("no value in %q", line)
	}
	se.Name = line[:i]
	rest := line[i:]
	if rest[0] == '{' {
		end, err := parseLabels(rest, se.Labels)
		if err != nil {
			return se, err
		}
		rest = rest[end:]
	}
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return se, fmt.Errorf("no value in %q", line)
	}
	v, err := parseFloat(fields[0])
	if err != nil {
		return se, fmt.Errorf("bad value in %q: %w", line, err)
	}
	se.Value = v
	return se, nil
}

// parseLabels reads {a="x",b="y"} from the start of s into l and returns
// the index just past the closing brace.
func parseLabels(s string, l Labels) (int, error) {
	i := 1
	for {
		for i < len(s) && (s[i] == ' ' || s[i] == ',') {
			i++
		}
		if i >= len(s) {
			return 0, fmt.Errorf("unterminated labels in %q", s)
		}
		if s[i] == '}' {
			return i + 1, nil
		}
		eq := strings.IndexByte(s[i:], '=')
		if eq < 0 || i+eq+1 >= len(s) || s[i+eq+1] != '"' {
			return 0, fmt.Errorf("bad label in %q", s)
		}
		name := strings.TrimSpace(s[i : i+eq])
		i += eq + 2
		var b strings.Builder
		for ; i < len(s) && s[i] != '"'; i++ {
			if s[i] == '\\' && i+1 < len(s) {
				i++
				switch s[i] {
				case 'n':
					b.WriteByte('\n')
				default:
					b.WriteByte(s[i])
				}
				continue
			}
			b.WriteByte(s[i])
		}
		if i >= len(s) {
			return 0, fmt.Errorf("unterminated label value in %q", s)
		}
		l[name] = b.String()
		i++
	}
}

func parseFloat(s string) (float64, error) {
	switch s {
	case "+Inf", "Inf":
		return math.Inf(1), nil
	case "-Inf":
		return math.Inf(-1), nil
	case "NaN":
		return math.NaN(), nil
	}
	return strconv.ParseFloat(s, 64)
}

// Matches reports whether l has every key/value in want.
func (l Labels) Matches(want Labels) bool {
	for k, v := range want {
		if l[k] != v {
			return false
		}
	}
	return true
}

// Has reports whether the family exists in this scrape. Garage creates
// most series on first use, so absence means "no data yet", not zero.
func (s *Sample) Has(name string) bool {
	f, ok := s.Families[name]
	return ok && len(f.Series) > 0
}

// Value returns the single series of a family matching want. ok is false
// if there is none.
func (s *Sample) Value(name string, want Labels) (float64, bool) {
	f, ok := s.Families[name]
	if !ok {
		return 0, false
	}
	for _, se := range f.Series {
		if se.Name == name && se.Labels.Matches(want) {
			return se.Value, true
		}
	}
	return 0, false
}

// Sum adds every series of a family matching want (e.g. all S3
// endpoints). ok is false if none matched.
func (s *Sample) Sum(name string, want Labels) (float64, bool) {
	f, ok := s.Families[name]
	if !ok {
		return 0, false
	}
	total, found := 0.0, false
	for _, se := range f.Series {
		if se.Name == name && se.Labels.Matches(want) {
			total += se.Value
			found = true
		}
	}
	return total, found
}

// LabelValues lists the distinct values of label across a family, sorted.
func (s *Sample) LabelValues(name, label string) []string {
	f, ok := s.Families[name]
	if !ok {
		return nil
	}
	seen := map[string]bool{}
	for _, se := range f.Series {
		if v, ok := se.Labels[label]; ok {
			seen[v] = true
		}
	}
	out := make([]string, 0, len(seen))
	for v := range seen {
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}
