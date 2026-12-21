package thresholds_test

import (
	"reflect"
	"slices"
	"testing"

	"github.com/volt-test/contract/thresholds"
)

// kindMetrics has a metric of every kind. The kinds ParseComparison takes
// have none: they are read without a metric.
var kindMetrics = []struct {
	kind   thresholds.Kind
	metric string
}{
	{thresholds.KindDuration, ""},
	{thresholds.KindSize, ""},
	{thresholds.KindCount, ""},
	{thresholds.KindRate, "error_rate"},
	{thresholds.KindThroughput, "rps"},
}

// read parses an operator and a value of kind k.
func read(k thresholds.Kind, metric, text string) (thresholds.Op, float64, bool) {
	if metric == "" {
		c, err := thresholds.ParseComparison(k, text)
		return c.Op, c.Value, err == nil
	}
	th, err := thresholds.Parse(metric + " " + text)
	return th.Op, th.Value, err == nil && th.Metric.Kind == k
}

// words returns every string of length min to max over alphabet.
func words(alphabet string, min, max int) []string {
	var out []string
	level := []string{""}
	for n := 0; ; n++ {
		if n >= min {
			out = append(out, level...)
		}
		if n == max {
			return out
		}
		next := make([]string, 0, len(level)*len(alphabet))
		for _, w := range level {
			for _, c := range alphabet {
				next = append(next, w+string(c))
			}
		}
		level = next
	}
}

// asciiCases returns s in every combination of ASCII letter cases.
func asciiCases(s string) []string {
	out := []string{""}
	for _, r := range s {
		forms := []rune{r}
		if r >= 'a' && r <= 'z' {
			forms = append(forms, r-'a'+'A')
		}
		var next []string
		for _, p := range out {
			for _, f := range forms {
				next = append(next, p+string(f))
			}
		}
		out = next
	}
	return out
}

// unitChars are the characters a unit can hold, with both micro signs.
const unitChars = "abcdefghijklmnopqrstuvwxyz%\u00b5\u03bc"

// Units lists exactly the units the parser reads: every short string, and
// every string one letter longer than a listed unit, is accepted only when
// it is listed.
func TestUnitsMatchParser(t *testing.T) {
	short := words(unitChars, 0, 3)
	if want := 1 + 29 + 29*29 + 29*29*29; len(short) != want {
		t.Fatalf("%d candidates, want %d", len(short), want)
	}
	for _, km := range kindMetrics {
		units, required := thresholds.Units(km.kind)
		listed := map[string]bool{"": !required}
		candidates := slices.Clone(short)
		for _, u := range units {
			for _, s := range u.Spellings {
				listed[s] = true
				candidates = append(candidates, s)
				for i := range s + "." { // every position, the end included
					for _, c := range unitChars {
						candidates = append(candidates, s[:i]+string(c)+s[i:])
					}
				}
			}
		}
		for _, c := range candidates {
			if _, _, ok := read(km.kind, km.metric, "< 1"+c); ok != listed[c] {
				t.Errorf("%s: unit %q accepted = %v, listed = %v", km.kind, c, ok, listed[c])
			}
		}
	}
}

// Every spelling of a unit, in every ASCII case, means the same as its
// name, and no two units of a kind mean the same.
func TestUnitSpellings(t *testing.T) {
	for _, km := range kindMetrics {
		units, _ := thresholds.Units(km.kind)
		byValue := map[float64]string{}
		for _, u := range units {
			if len(u.Spellings) == 0 || u.Spellings[0] != u.Name {
				t.Errorf("%s: spellings of %q are %q, want the name first", km.kind, u.Name, u.Spellings)
			}
			_, want, ok := read(km.kind, km.metric, "< 1"+u.Name)
			if !ok {
				t.Errorf("%s: %q is not accepted", km.kind, u.Name)
				continue
			}
			if other, dup := byValue[want]; dup {
				t.Errorf("%s: %q and %q are the same unit", km.kind, other, u.Name)
			}
			byValue[want] = u.Name
			for _, s := range u.Spellings {
				for _, v := range asciiCases(s) {
					if _, got, ok := read(km.kind, km.metric, "< 1"+v); !ok || got != want {
						t.Errorf("%s: 1%s = %v, %v; want %v as 1%s", km.kind, v, got, ok, want, u.Name)
					}
				}
			}
		}
	}
	// Unicode case folding would accept these: capital Mu, the Kelvin sign
	// and the long s.
	for _, c := range []struct {
		kind thresholds.Kind
		unit string
	}{
		{thresholds.KindDuration, "\u039cs"},
		{thresholds.KindDuration, "m\u017f"},
		{thresholds.KindSize, "\u212ab"},
		{thresholds.KindSize, "\u212aib"},
	} {
		if _, _, ok := read(c.kind, "", "< 1"+c.unit); ok {
			t.Errorf("%s: %q is accepted", c.kind, c.unit)
		}
	}
}

// Operators lists exactly the operators the parser reads.
func TestOperatorsMatchParser(t *testing.T) {
	ops := thresholds.Operators()
	if want := []string{"<", "<=", ">", ">=", "=="}; !reflect.DeepEqual(ops, want) {
		t.Errorf("Operators() = %q, want %q", ops, want)
	}
	listed := map[string]bool{}
	for _, o := range ops {
		listed[o] = true
	}
	candidates := words("<>=!", 1, 3)
	if want := 4 + 16 + 64; len(candidates) != want {
		t.Fatalf("%d candidates, want %d", len(candidates), want)
	}
	values := map[thresholds.Kind]string{
		thresholds.KindDuration:   "1ms",
		thresholds.KindSize:       "1kb",
		thresholds.KindCount:      "1",
		thresholds.KindRate:       "1%",
		thresholds.KindThroughput: "1",
	}
	for _, km := range kindMetrics {
		for _, c := range candidates {
			for _, space := range []string{"", " "} {
				op, _, ok := read(km.kind, km.metric, c+space+values[km.kind])
				if ok != listed[c] {
					t.Errorf("%s: operator %q accepted = %v, listed = %v", km.kind, c, ok, listed[c])
				}
				if ok && op.String() != c {
					t.Errorf("%s: operator %q read as %s", km.kind, c, op)
				}
			}
		}
	}
}

// A caller that changes a result does not change the next one.
func TestCatalogReturnsFreshSlices(t *testing.T) {
	ops := thresholds.Operators()
	ops[0] = "x"
	if got := thresholds.Operators()[0]; got != "<" {
		t.Errorf("Operators()[0] = %q after a caller changed its copy", got)
	}
	for _, km := range kindMetrics {
		units, _ := thresholds.Units(km.kind)
		want, _ := thresholds.Units(km.kind)
		for i := range units {
			units[i].Name = "x"
			for j := range units[i].Spellings {
				units[i].Spellings[j] = "x"
			}
		}
		for i, u := range want {
			if u.Name == "x" || u.Spellings[0] == "x" {
				t.Errorf("%s: unit %d shares memory between calls", km.kind, i)
			}
		}
		if got, _ := thresholds.Units(km.kind); !reflect.DeepEqual(got, want) {
			t.Errorf("Units(%s) = %q after a caller changed its copy, want %q", km.kind, got, want)
		}
	}
}
