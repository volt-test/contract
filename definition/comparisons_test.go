package definition_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/volt-test/contract/definition"
	"github.com/volt-test/contract/thresholds"
)

const (
	comparisonsPath        = "../schema/comparisons.json"
	comparisonFixturesPath = "../testdata/comparisons.json"
	updateComparisons      = "go test ./definition -run TestComparisons -update"
)

// The published form of the comparison grammar. Structs, not maps, keep
// the key order fixed.
type (
	comparisonsDoc struct {
		Operators   []string       `json:"operators"`
		Kinds       kindsDoc       `json:"kinds"`
		Comparisons comparisonKeys `json:"comparisons"`
		Metrics     []metricDoc    `json:"metrics"`
	}
	kindsDoc struct {
		Duration   kindDoc `json:"duration"`
		Size       kindDoc `json:"size"`
		Count      kindDoc `json:"count"`
		Rate       kindDoc `json:"rate"`
		Throughput kindDoc `json:"throughput"`
	}
	kindDoc struct {
		Units        []unitDoc `json:"units"`
		UnitRequired bool      `json:"unit_required"`
		Whole        bool      `json:"whole"`
	}
	unitDoc struct {
		Name      string   `json:"name"`
		Spellings []string `json:"spellings"`
	}
	comparisonKeys struct {
		Count    string `json:"count"`
		Duration string `json:"duration"`
		Size     string `json:"size"`
	}
	metricDoc struct {
		Name string `json:"name"`
		Kind string `json:"kind"`
		Step bool   `json:"step"`
	}
)

// comparisonRow is one row of testdata/comparisons.json. Number is as
// written in Text; Unit is the unit's name, "" for none.
type comparisonRow struct {
	Kind     string `json:"kind"`
	Text     string `json:"text"`
	OK       bool   `json:"ok"`
	Operator string `json:"operator"`
	Number   string `json:"number"`
	Unit     string `json:"unit"`
	Message  string `json:"message"`
}

// comparisonInputs are the fixture rows before parsing. The parts are
// written by hand, and only for a text that parses.
var comparisonInputs = []struct{ kind, text, operator, number, unit string }{
	{"duration", "< 500ms", "<", "500", "ms"},
	{"duration", "<500MS", "<", "500", "ms"},
	{"duration", "< 0.5s", "<", "0.5", "s"},
	{"duration", "< 500us", "<", "500", "us"},
	{"duration", "< 500\u00b5s", "<", "500", "us"},
	{"duration", "< 500\u03bcs", "<", "500", "us"},
	{"duration", "  <=  1s  ", "<=", "1", "s"},
	{"duration", "== 2m", "==", "2", "m"},
	{"duration", "< 500", "", "", ""},
	{"duration", "< ms", "", "", ""},
	{"duration", "<", "", "", ""},
	{"duration", "500ms", "", "", ""},
	{"duration", "!= 5ms", "", "", ""},
	{"duration", "= 5ms", "", "", ""},
	{"duration", "< 500 ms", "", "", ""},
	{"duration", "< .5s", "", "", ""},
	{"duration", "< 5.s", "", "", ""},
	{"duration", "< -5ms", "", "", ""},
	{"duration", "< +5ms", "", "", ""},
	{"duration", "< 5e3ms", "", "", ""},
	{"duration", "< 5ns", "", "", ""},
	{"duration", "< 5 parsecs", "", "", ""},
	{"duration", "< 5\u039cs", "", "", ""},
	{"duration", "p95 < 500ms", "", "", ""},
	{"duration", "fast", "", "", ""},
	{"size", "< 50kb", "<", "50", "kb"},
	{"size", "< 50KiB", "<", "50", "kib"},
	{"size", "> 0", ">", "0", ""},
	{"size", "< 1.5kb", "<", "1.5", "kb"},
	{"size", "< 1.5b", "", "", ""},
	{"size", "< 5\u212ab", "", "", ""},
	{"size", "< 5tb", "", "", ""},
	{"size", "< kb", "", "", ""},
	{"count", "> 0", ">", "0", ""},
	{"count", ">0", ">", "0", ""},
	{"count", ">= 10", ">=", "10", ""},
	{"count", "> 1.5", "", "", ""},
	{"count", "> 5items", "", "", ""},
	{"count", ">", "", "", ""},
}

// encodePublished writes v as the published files are written.
func encodePublished(t *testing.T, v any) []byte {
	t.Helper()
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// checkPublished compares a committed file with got, or writes it with
// -update.
func checkPublished(t *testing.T, path string, got []byte) {
	t.Helper()
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v (run: %s)", err, updateComparisons)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s is stale; run: %s", path, updateComparisons)
	}
}

// metricKind reads a metric's kind from a valid threshold for it.
func metricKind(t *testing.T, name string) (kind thresholds.Kind, step bool) {
	t.Helper()
	for _, value := range []string{"1", "1ms", "1%"} {
		if th, err := thresholds.Parse(name + " < " + value); err == nil {
			return th.Metric.Kind, th.ValidFor(thresholds.ScopeStep) == nil
		}
	}
	t.Fatalf("no valid threshold found for metric %s", name)
	return 0, false
}

// describeKind lists a kind's units. metric is a metric of that kind, to
// find out whether the parser takes a fraction with any of them.
func describeKind(k thresholds.Kind, metric string) kindDoc {
	units, required := thresholds.Units(k)
	doc := kindDoc{Units: []unitDoc{}, UnitRequired: required, Whole: true}
	suffixes := []string{""}
	for _, u := range units {
		doc.Units = append(doc.Units, unitDoc(u))
		suffixes = append(suffixes, u.Name)
	}
	for _, s := range suffixes {
		if _, err := thresholds.Parse(metric + " < 1.5" + s); err == nil {
			doc.Whole = false
		}
	}
	return doc
}

func generateComparisons(t *testing.T) []byte {
	t.Helper()
	doc := comparisonsDoc{Operators: thresholds.Operators()}
	metricOf := map[thresholds.Kind]string{}
	for _, name := range thresholds.Metrics() {
		kind, step := metricKind(t, name)
		doc.Metrics = append(doc.Metrics, metricDoc{Name: name, Kind: kind.String(), Step: step})
		metricOf[kind] = name
	}
	kind := func(k thresholds.Kind) kindDoc {
		if metricOf[k] == "" {
			t.Fatalf("no metric of kind %s", k)
		}
		return describeKind(k, metricOf[k])
	}
	doc.Kinds = kindsDoc{
		Duration:   kind(thresholds.KindDuration),
		Size:       kind(thresholds.KindSize),
		Count:      kind(thresholds.KindCount),
		Rate:       kind(thresholds.KindRate),
		Throughput: kind(thresholds.KindThroughput),
	}
	doc.Comparisons = comparisonKeys{
		Count:    definition.ComparisonKindsForTest["count"].String(),
		Duration: definition.ComparisonKindsForTest["duration"].String(),
		Size:     definition.ComparisonKindsForTest["size"].String(),
	}
	return encodePublished(t, doc)
}

// checkMessage is a comparison error as a definition problem shows it.
func checkMessage(err error) string {
	return strings.TrimPrefix(err.Error(), "thresholds: ")
}

func generateComparisonFixtures(t *testing.T) []byte {
	t.Helper()
	rows := make([]comparisonRow, 0, len(comparisonInputs))
	for _, in := range comparisonInputs {
		row := comparisonRow{Kind: in.kind, Text: in.text, Operator: in.operator, Number: in.number, Unit: in.unit}
		if _, err := thresholds.ParseComparison(definition.ComparisonKindsForTest[in.kind], in.text); err != nil {
			row.Message = checkMessage(err)
		} else {
			row.OK = true
		}
		rows = append(rows, row)
	}
	return encodePublished(t, rows)
}

func TestComparisonsUpToDate(t *testing.T) {
	checkPublished(t, comparisonsPath, generateComparisons(t))
}

func TestComparisonsFixturesUpToDate(t *testing.T) {
	checkPublished(t, comparisonFixturesPath, generateComparisonFixtures(t))
}

// The published comparison keys are exactly the check keys Parse reads as
// comparisons, and every kind named in the file is described in it.
func TestComparisonsMatchCheckKeys(t *testing.T) {
	var doc struct {
		Kinds       map[string]kindDoc `json:"kinds"`
		Comparisons map[string]string  `json:"comparisons"`
		Metrics     []metricDoc        `json:"metrics"`
	}
	if err := json.Unmarshal(readFile(t, comparisonsPath), &doc); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{}
	for key, kind := range definition.ComparisonKindsForTest {
		want[key] = kind.String()
	}
	if !reflect.DeepEqual(doc.Comparisons, want) {
		t.Errorf("comparisons = %v, want %v", doc.Comparisons, want)
	}
	for key, kind := range doc.Comparisons {
		if _, ok := doc.Kinds[kind]; !ok {
			t.Errorf("comparison %s has kind %s, which is not described", key, kind)
		}
	}
	for _, m := range doc.Metrics {
		if _, ok := doc.Kinds[m.Kind]; !ok {
			t.Errorf("metric %s has kind %s, which is not described", m.Name, m.Kind)
		}
	}
	for name, k := range doc.Kinds {
		if k.Whole != (name == "count") {
			t.Errorf("kind %s has whole = %v", name, k.Whole)
		}
	}
}

// Every fixture row agrees with ParseComparison and, when it is invalid,
// with the problem Parse reports for a check that holds it.
func TestComparisonsFixtures(t *testing.T) {
	checks := map[string]map[string]any{
		"duration": {"type": "timing"},
		"size":     {"type": "body"},
		"count":    {"type": "json", "selector": "$.items"},
	}
	var rows []comparisonRow
	if err := json.Unmarshal(readFile(t, comparisonFixturesPath), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != len(comparisonInputs) {
		t.Fatalf("%d rows, want %d", len(rows), len(comparisonInputs))
	}
	for _, row := range rows {
		t.Run(row.Kind+" "+row.Text, func(t *testing.T) {
			kind, known := definition.ComparisonKindsForTest[row.Kind]
			if !known {
				t.Fatalf("unknown kind %q", row.Kind)
			}
			check := checks[row.Kind]
			check[row.Kind] = row.Text
			_, err := definition.Parse(withChecks(t, check))

			got, perr := thresholds.ParseComparison(kind, row.Text)
			if (perr == nil) != row.OK {
				t.Fatalf("ok = %v, ParseComparison error = %v", row.OK, perr)
			}
			if !row.OK {
				if row.Operator+row.Number+row.Unit != "" {
					t.Errorf("an invalid row has parts: %+v", row)
				}
				if want := checkMessage(perr); row.Message != want {
					t.Errorf("message = %q, want %q", row.Message, want)
				}
				var ve *definition.ValidationError
				if !errors.As(err, &ve) || len(ve.Problems) != 1 {
					t.Fatalf("Parse error = %v, want one problem", err)
				}
				if p := ve.Problems[0]; p.Path != check0+"."+row.Kind || p.Message != row.Message {
					t.Errorf("problem = %+v, want the row's message at %s.%s", p, check0, row.Kind)
				}
				return
			}
			if err != nil {
				t.Errorf("Parse: %v", err)
			}
			if row.Message != "" {
				t.Errorf("a valid row has the message %q", row.Message)
			}
			if !slices.Contains(thresholds.Operators(), row.Operator) {
				t.Errorf("operator %q is not in Operators()", row.Operator)
			}
			units, _ := thresholds.Units(kind)
			if row.Unit != "" && !slices.ContainsFunc(units, func(u thresholds.Unit) bool { return u.Name == row.Unit }) {
				t.Errorf("unit %q is not the name of a %s unit", row.Unit, row.Kind)
			}
			rest, hasOp := strings.CutPrefix(strings.TrimSpace(row.Text), row.Operator)
			if !hasOp || !strings.HasPrefix(strings.TrimSpace(rest), row.Number) {
				t.Errorf("%q does not start with %q and then %q", row.Text, row.Operator, row.Number)
			}
			parts, err := thresholds.ParseComparison(kind, row.Operator+" "+row.Number+row.Unit)
			if err != nil {
				t.Fatalf("the parts do not parse: %v", err)
			}
			if parts.Op != got.Op || parts.Value != got.Value {
				t.Errorf("the parts read as %s %v, the text as %s %v", parts.Op, parts.Value, got.Op, got.Value)
			}
		})
	}
}
