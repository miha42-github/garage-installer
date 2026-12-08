// Package filter is the ACTIVITY tables' query language (PHASE_4 §4.3/§4.6),
// after macmon's process filter:
//
//	Put                    any text column contains "put" (case-insensitive)
//	endpoint:Put           the endpoint column contains "put"
//	endpoint:=PutObject    … equals it exactly
//	p95:>10ms  req:>=1     numeric comparisons (>, >=, <, <=, =); a bare
//	                       number means >= (mem:500m = at least 500 MiB)
//	!to:legacy2               negation
//	a b                    space = AND
//	a, b                   comma = OR
//
// Numbers take the column's units: durations 250us/10ms/2s, sizes
// 500k/1.5m/2g/1t (powers of 1024), counts 1.5k/2m (powers of 1000).
package filter

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

// Kind is a column's type, which decides how a value is compared.
type Kind int

const (
	Text Kind = iota
	Number
	Duration // seconds
	Bytes
)

// Field is one cell. Known=false (no data, shown as "–") never matches a
// numeric comparison.
type Field struct {
	Kind  Kind
	Text  string
	Num   float64
	Known bool
}

// T and N build fields.
func T(s string) Field { return Field{Kind: Text, Text: s, Known: true} }

// N is a numeric field; nil means unknown.
func N(k Kind, v *float64) Field {
	if v == nil {
		return Field{Kind: k}
	}
	return Field{Kind: k, Num: *v, Known: true}
}

// Row is one table row by column key.
type Row map[string]Field

type term struct {
	neg   bool
	key   string // "" = any text column
	op    string // "", ">", ">=", "<", "<=", "="
	value string
}

// Filter is a parsed query; the zero value matches everything.
type Filter struct {
	Raw    string
	groups [][]term // OR of ANDs
}

// Parse reads a query. Errors are about syntax only; Validate checks
// the keys against a table.
func Parse(q string) (Filter, error) {
	f := Filter{Raw: q}
	for _, part := range strings.Split(q, ",") {
		var group []term
		for _, w := range strings.Fields(part) {
			t := term{}
			if strings.HasPrefix(w, "!") {
				t.neg, w = true, w[1:]
			}
			if k, val, ok := strings.Cut(w, ":"); ok {
				t.key = strings.ToLower(k)
				for _, op := range []string{">=", "<=", ">", "<", "="} {
					if rest, ok := strings.CutPrefix(val, op); ok {
						t.op, val = op, rest
						break
					}
				}
				if t.key == "" || val == "" {
					return Filter{Raw: q}, fmt.Errorf("incomplete term %q", w)
				}
				t.value = val
			} else {
				if w == "" {
					return Filter{Raw: q}, fmt.Errorf("empty term")
				}
				t.value = strings.ToLower(w)
			}
			group = append(group, t)
		}
		if len(group) > 0 {
			f.groups = append(f.groups, group)
		}
	}
	return f, nil
}

// Empty reports whether the filter matches everything.
func (f Filter) Empty() bool { return len(f.groups) == 0 }

// Validate checks every key exists in the table (keys = column keys) and
// that numeric values parse with that column's units.
func (f Filter) Validate(kinds map[string]Kind) error {
	for _, g := range f.groups {
		for _, t := range g {
			if t.key == "" {
				continue
			}
			k, ok := kinds[t.key]
			if !ok {
				names := make([]string, 0, len(kinds))
				for n := range kinds {
					names = append(names, n)
				}
				sort.Strings(names)
				return fmt.Errorf("no column %q (try: %s)", t.key, strings.Join(names, ", "))
			}
			if k != Text {
				if _, err := parseNum(t.value, k); err != nil {
					return fmt.Errorf("%s: %v", t.key, err)
				}
			} else if t.op != "" && t.op != "=" {
				return fmt.Errorf("%s is text: use %s:word or %s:=exact", t.key, t.key, t.key)
			}
		}
	}
	return nil
}

// Match reports whether r passes the filter.
func (f Filter) Match(r Row) bool {
	if f.Empty() {
		return true
	}
	for _, g := range f.groups {
		all := true
		for _, t := range g {
			if t.match(r) == t.neg {
				all = false
				break
			}
		}
		if all {
			return true
		}
	}
	return false
}

func (t term) match(r Row) bool {
	if t.key == "" {
		for _, fl := range r {
			if fl.Kind == Text && strings.Contains(strings.ToLower(fl.Text), t.value) {
				return true
			}
		}
		return false
	}
	fl, ok := r[t.key]
	if !ok {
		return false
	}
	if fl.Kind == Text {
		if t.op == "=" {
			return strings.EqualFold(fl.Text, t.value)
		}
		return strings.Contains(strings.ToLower(fl.Text), strings.ToLower(t.value))
	}
	if !fl.Known {
		return false
	}
	want, err := parseNum(t.value, fl.Kind)
	if err != nil {
		return false
	}
	switch t.op {
	case ">":
		return fl.Num > want
	case "<":
		return fl.Num < want
	case "<=":
		return fl.Num <= want
	case "=":
		return math.Abs(fl.Num-want) <= 1e-9*math.Max(1, math.Abs(want))
	default: // ">=" and bare
		return fl.Num >= want
	}
}

// parseNum reads a number with the units its column kind allows.
func parseNum(s string, k Kind) (float64, error) {
	ls := strings.ToLower(strings.TrimSpace(s))
	type unit struct {
		suffix string
		mult   float64
	}
	var units []unit
	switch k {
	case Duration:
		units = []unit{{"us", 1e-6}, {"µs", 1e-6}, {"ms", 1e-3}, {"s", 1}, {"m", 60}, {"h", 3600}}
	case Bytes:
		units = []unit{{"kib", 1 << 10}, {"mib", 1 << 20}, {"gib", 1 << 30}, {"tib", 1 << 40},
			{"kb", 1 << 10}, {"mb", 1 << 20}, {"gb", 1 << 30}, {"tb", 1 << 40},
			{"k", 1 << 10}, {"m", 1 << 20}, {"g", 1 << 30}, {"t", 1 << 40}, {"b", 1}}
	default:
		units = []unit{{"k", 1e3}, {"m", 1e6}, {"%", 1}}
	}
	mult := 1.0
	for _, u := range units {
		if rest, ok := strings.CutSuffix(ls, u.suffix); ok && rest != "" {
			ls, mult = rest, u.mult
			break
		}
	}
	n, err := strconv.ParseFloat(ls, 64)
	if err != nil {
		return 0, fmt.Errorf("can't read %q as a number", s)
	}
	return n * mult, nil
}
