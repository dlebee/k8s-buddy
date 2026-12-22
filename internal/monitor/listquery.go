package monitor

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// The search box of a resource list. Words are separated by spaces and a row must match all of them:
//
//	web            the name, namespace, status or any column contains "web"
//	web*           one of those starts with "web" (* stands for any text; the whole value must fit)
//	name:web       only the name; also namespace: (ns:), cluster:, status: and every column of the list
//	-status:done   leaves out the rows that match
//	"two words"    keeps the space, also after a column: message:"timed out"
//
// A plain word doesn't look at the cluster's name: a cluster called "rpc" would otherwise put all
// its rows in a search for the rpc pods. cluster:rpc asks for it.
type searchTerm struct {
	field  string // normalized column name, "" for a plain word
	text   string // lower case
	negate bool
}

const (
	fieldName      = "name"
	fieldNamespace = "namespace"
	fieldCluster   = "cluster"
	fieldStatus    = "status"
)

// fieldKey makes a column name typeable: "Cluster IP" is clusterip:, "Up-to-date" is up-to-date:.
func fieldKey(label string) string {
	return strings.ToLower(strings.Join(strings.Fields(label), ""))
}

// parseSearch reads the search box. "x:y" is only a column search when the list has a column x, so
// an image like nginx:1.27 is still found as typed.
func parseSearch(s string, columns []string) []searchTerm {
	fields := map[string]string{"name": fieldName, "ns": fieldNamespace, "namespace": fieldNamespace, "cluster": fieldCluster, "status": fieldStatus}
	for _, c := range columns {
		if k := fieldKey(c); k != "" && fields[k] == "" {
			fields[k] = k
		}
	}
	var out []searchTerm
	for _, w := range searchWords(strings.ToLower(s)) {
		t := searchTerm{}
		if rest, ok := strings.CutPrefix(w, "-"); ok {
			t.negate, w = true, rest
		}
		if k, v, ok := strings.Cut(w, ":"); ok && fields[k] != "" {
			t.field, w = fields[k], v
		}
		t.text = strings.ReplaceAll(w, `"`, "")
		if t.text == "" {
			continue // still being typed: "-" or "name:"
		}
		out = append(out, t)
	}
	return out
}

// searchWords splits at spaces outside double quotes.
func searchWords(s string) []string {
	quoted := false
	return strings.FieldsFunc(s, func(r rune) bool {
		if r == '"' {
			quoted = !quoted
		}
		return !quoted && unicode.IsSpace(r)
	})
}

func (t searchTerm) matches(r Resource, columns []string) bool {
	return t.found(r, columns) != t.negate
}

func (t searchTerm) found(r Resource, columns []string) bool {
	switch t.field {
	case fieldName:
		return textMatches(r.Name, t.text)
	case fieldNamespace:
		return textMatches(r.Namespace, t.text)
	case fieldCluster:
		return textMatches(r.Cluster, t.text)
	case fieldStatus:
		return textMatches(r.Status, t.text)
	case "":
		return textMatches(r.Name, t.text) || textMatches(r.Namespace, t.text) || textMatches(r.Status, t.text) ||
			slices.ContainsFunc(r.Cols, func(v string) bool { return textMatches(v, t.text) })
	}
	for i, c := range columns {
		if i < len(r.Cols) && fieldKey(c) == t.field && textMatches(r.Cols[i], t.text) {
			return true
		}
	}
	return false
}

// textMatches: pattern (lower case) is somewhere in value or, with a * in it, fits all of value.
func textMatches(value, pattern string) bool {
	value = strings.ToLower(value)
	parts := strings.Split(pattern, "*")
	if len(parts) == 1 {
		return strings.Contains(value, pattern)
	}
	rest, ok := strings.CutPrefix(value, parts[0])
	if !ok {
		return false
	}
	for _, p := range parts[1 : len(parts)-1] {
		_, after, ok := strings.Cut(rest, p)
		if !ok {
			return false
		}
		rest = after
	}
	return strings.HasSuffix(rest, parts[len(parts)-1])
}

var healthOrder = map[Health]int{HealthBad: 0, HealthWarn: 1, HealthNeutral: 2, HealthOK: 3}

// columnCompare orders rows by the column with this id, as the overview names them: health, name,
// namespace, cluster, status, cpu, memory, started, age, or "c:" and the label of one of the list's
// own columns. CPU and memory put the heaviest first, started and age the newest. Nil for an unknown
// column.
func columnCompare(id string, columns []string) func(a, b Resource) int {
	text := func(get func(Resource) string) func(a, b Resource) int {
		return func(a, b Resource) int { return compareValues(get(a), get(b)) }
	}
	switch id {
	case "health":
		return func(a, b Resource) int { return cmp.Compare(healthOrder[a.Health], healthOrder[b.Health]) }
	case "name":
		return func(a, b Resource) int { return strings.Compare(a.Name, b.Name) }
	case "namespace":
		return func(a, b Resource) int { return strings.Compare(a.Namespace, b.Namespace) }
	case "cluster":
		return func(a, b Resource) int { return strings.Compare(a.Cluster, b.Cluster) }
	case "status":
		return func(a, b Resource) int { return strings.Compare(a.Status, b.Status) }
	case "started":
		return func(a, b Resource) int { return b.Started.Compare(a.Started) }
	case "age":
		return func(a, b Resource) int { return b.Created.Compare(a.Created) }
	case "cpu", "memory":
		return func(a, b Resource) int {
			switch {
			case a.Usage != nil && b.Usage != nil:
				return cmpUsage(b.Usage, a.Usage, id)
			case a.Usage != nil:
				return -1
			case b.Usage != nil:
				return 1
			}
			return 0
		}
	}
	if label, ok := strings.CutPrefix(id, "c:"); ok {
		if i := slices.Index(columns, label); i >= 0 {
			return text(func(r Resource) string {
				if i < len(r.Cols) {
					return r.Cols[i]
				}
				return ""
			})
		}
	}
	return nil
}

// compareValues orders amounts by size: numbers ("2" before "10", also "2/3" before "10/10"), then
// times ("45s" before "10m"), then sizes ("20Gi" before "100Gi"), and all of them before text.
func compareValues(a, b string) int {
	ka, x := amount(a)
	kb, y := amount(b)
	return cmp.Or(cmp.Compare(ka, kb), cmp.Compare(x, y), strings.Compare(a, b))
}

const (
	kindNumber = iota
	kindTime
	kindSize
	kindText
)

var sizeUnits = map[string]float64{"Ki": 1 << 10, "Mi": 1 << 20, "Gi": 1 << 30, "Ti": 1 << 40, "Pi": 1 << 50,
	"k": 1e3, "M": 1e6, "G": 1e9, "T": 1e12, "P": 1e15}

func amount(s string) (kind int, v float64) {
	n, _, _ := strings.Cut(s, "/")
	if f, err := strconv.ParseFloat(n, 64); err == nil && f == f { // not "NaN"
		return kindNumber, f
	}
	days, rest := 0, s
	if d, after, ok := strings.Cut(s, "d"); ok {
		if n, err := strconv.Atoi(d); err == nil {
			days, rest = n, cmp.Or(after, "0")
		}
	}
	if d, err := time.ParseDuration(rest); err == nil {
		return kindTime, float64(days)*86400 + d.Seconds()
	}
	if i := strings.LastIndexAny(s, "0123456789"); i >= 0 {
		if f, err := strconv.ParseFloat(s[:i+1], 64); err == nil && sizeUnits[s[i+1:]] > 0 {
			return kindSize, f * sizeUnits[s[i+1:]]
		}
	}
	return kindText, 0
}
