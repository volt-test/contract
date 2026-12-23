package definition_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/volt-test/contract/definition"
	"github.com/volt-test/contract/thresholds"
)

const (
	thresholdFormsPath   = "../testdata/threshold_forms.json"
	updateThresholdForms = "go test ./definition -run TestThresholdForms -update"
	// thresholdFormsSHA256 is the sha256 of thresholdFormsPath. Consumers
	// that keep a copy of the file pin the same value.
	thresholdFormsSHA256 = "551218f49655829bf7053af21cef3578532dda481374781b57ac87908a537640"
	// abortDelay is the delay_abort the abort rows are checked with.
	abortDelay = "30s"

	testThreshold     = "thresholds[0]"
	scenarioThreshold = "scenarios[0].thresholds[0]"
	stepThreshold     = "scenarios[0].steps[0].thresholds[0]"
)

// thresholdForm is one row of testdata/threshold_forms.json. The parts are
// set only when OK, as written in Text (Unit is "" for none); they are null
// otherwise. OK is for the test and scenario scopes, StepOK for a step.
type thresholdForm struct {
	ID       string  `json:"id"`
	Text     string  `json:"text"`
	OK       bool    `json:"ok"`
	Metric   *string `json:"metric"`
	Kind     *string `json:"kind"`
	Operator *string `json:"operator"`
	Number   *string `json:"number"`
	Unit     *string `json:"unit"`
	StepOK   bool    `json:"step_ok"`
	Message  string  `json:"message"`
}

// formInput is a row before parsing. Text is built from its parts, and
// the parts are kept only when the text parses; a text built whole has
// none.
type formInput struct {
	id, text                 string
	metric, op, number, unit string
	hasParts                 bool
}

func formOf(id, lead, metric, gap1, op, gap2, number, unit, trail string) formInput {
	return formInput{
		id: id, text: lead + metric + gap1 + op + gap2 + number + unit + trail,
		metric: metric, op: op, number: number, unit: unit, hasParts: true,
	}
}

// spaced is the usual form: one space around the operator.
func spaced(id, metric, op, number, unit string) formInput {
	return formOf(id, "", metric, " ", op, " ", number, unit, "")
}

func wholeText(id, text string) formInput { return formInput{id: id, text: text} }

// sampleValue is a valid number and unit for a metric of kind k.
func sampleValue(k thresholds.Kind) (number, unit string) {
	switch k {
	case thresholds.KindDuration:
		return "500", "ms"
	case thresholds.KindSize:
		return "50", "kb"
	case thresholds.KindRate:
		return "1", "%"
	case thresholds.KindThroughput:
		return "10", ""
	}
	return "0", ""
}

// notOffered are catalog metrics the builder (a form editor for
// definitions) does not offer: the sizes, and the aliases of ttfb_avg and
// iteration_duration_avg.
var notOffered = []string{"bytes_received", "bytes_sent", "iteration_duration", "ttfb"}

// defaultComparison is the comparison the builder writes for a metric it
// offers; ok is false for a metric it does not offer.
func defaultComparison(metric string) (comparison string, ok bool) {
	if slices.Contains(notOffered, metric) {
		return "", false
	}
	switch metric {
	case "error_rate":
		return "< 1%", true
	case "check_rate":
		return ">= 99%", true
	case "failed", "dropped_iterations", "interrupted_iterations":
		return "== 0", true
	case "rps":
		return ">= 10", true
	case "requests", "iterations":
		return "> 0", true
	}
	if strings.HasPrefix(metric, "iteration_duration_") {
		return "< 5s", true
	}
	return "< 500ms", true
}

// defaultForm is the default row of a metric the builder offers.
func defaultForm(id, metric string) formInput {
	comparison, _ := defaultComparison(metric)
	op, value, _ := strings.Cut(comparison, " ")
	end := len(value)
	for end > 0 && !isDigitByte(value[end-1]) {
		end--
	}
	return spaced(id, metric, op, value[:end], value[end:])
}

func isDigitByte(c byte) bool { return c >= '0' && c <= '9' }

func thresholdFormInputs(t *testing.T) []formInput {
	t.Helper()
	var in []formInput
	kinds := map[string]thresholds.Kind{}
	for _, m := range thresholds.Metrics() {
		kinds[m], _ = metricKind(t, m)
	}

	// Every metric with every operator.
	for _, m := range thresholds.Metrics() {
		number, unit := sampleValue(kinds[m])
		for _, op := range thresholds.Operators() {
			in = append(in, spaced("op/"+m+"/"+op, m, op, number, unit))
		}
	}

	// Every metric with every unit spelling of its kind, and with none.
	for _, m := range thresholds.Metrics() {
		number, _ := sampleValue(kinds[m])
		units, _ := thresholds.Units(kinds[m])
		for _, u := range units {
			for _, s := range u.Spellings {
				in = append(in, spaced("unit/"+m+"/"+s, m, "<", number, s))
			}
		}
		in = append(in, spaced("unit/"+m+"/none", m, "<", number, ""))
	}
	// Fractions with every unit. Whether a size is whole bytes depends on
	// the number and the unit together (0.1kib is 102.4 bytes).
	for _, f := range []struct {
		metric  string
		numbers []string
	}{
		{"p95", []string{"1.5", "0.5"}},
		{"bytes_received", []string{"1.5", "0.5", "0.1", "0.0005"}},
	} {
		m := f.metric
		units, _ := thresholds.Units(kinds[m])
		spellings := []string{}
		for _, u := range units {
			spellings = append(spellings, u.Spellings...)
		}
		spellings = append(spellings, "")
		for _, s := range spellings {
			name := s
			if name == "" {
				name = "none"
			}
			for _, n := range f.numbers {
				in = append(in, spaced("unit/"+m+"/"+name+"/"+n, m, "<", n, s))
			}
		}
	}

	// Number forms for each kind.
	tiny := "0." + strings.Repeat("0", 400) + "1"
	huge := "1" + strings.Repeat("0", 400)
	for _, k := range []struct{ kind, metric, unit string }{
		{"duration", "p95", "ms"},
		{"size", "bytes_received", ""},
		{"count", "requests", ""},
		{"rate", "error_rate", "%"},
		{"throughput", "rps", ""},
	} {
		numbers := []string{"5", "5.", ".5", "0", "00", "1.0", "1.5", "1.50"}
		if k.kind == "rate" {
			numbers = append(numbers, "100", "100.5", "0.05")
		}
		for _, n := range numbers {
			in = append(in, spaced("num/"+k.kind+"/"+n, k.metric, "<", n, k.unit))
		}
		in = append(in,
			spaced("num/"+k.kind+"/tiny", k.metric, "<", tiny, k.unit),
			spaced("num/"+k.kind+"/huge", k.metric, "<", huge, k.unit))
	}

	// Spacing and case.
	in = append(in,
		formOf("space/none", "", "rps", "", ">=", "", "50", "", ""),
		formOf("space/padded", "  ", "p95", "", "<", "", "500", "ms", "  "),
		formOf("space/tabs", "", "p95", "\t", "<", "\t", "500", "ms", ""),
		formOf("space/tab-ends", "\t", "p95", " ", "<", " ", "500", "ms", "\t"),
		formOf("space/double-before-value", "", "p95", " ", "<", "  ", "500", "ms", ""),
		formOf("space/double-before-operator", "", "p95", "  ", "<", " ", "500", "ms", ""),
		formOf("space/lf-end", "", "p95", " ", "<", " ", "500", "ms", "\n"),
		formOf("space/crlf-end", "", "p95", " ", "<", " ", "500", "ms", "\r\n"),
		formOf("space/lf-inside", "", "p95", "\n", "<", " ", "500", "ms", ""),
		formOf("space/cr-inside", "", "p95", " ", "<", "\r", "500", "ms", ""),
		formOf("space/lf-start", "\n", "p95", " ", "<", " ", "500", "ms", ""),
		wholeText("space/nbsp", "p95\u00a0< 500ms"),
		wholeText("space/number-unit", "p95 < 500 ms"),
		wholeText("space/empty", ""),
		wholeText("space/blank", "   "),
		wholeText("space/metric-only", "p95"),
		wholeText("space/metric-operator", "p95 <"),
		wholeText("space/metric-operator-space", "p95 < "),
		wholeText("case/metric-upper", "P95 < 500ms"),
		wholeText("case/rate-metric-upper", "Error_rate < 1%"),
		spaced("case/unit-upper", "p95", "<", "500", "MS"),
		spaced("case/unit-mixed", "p95", "<", "500", "Ms"),
		spaced("case/micro-upper", "p95", "<", "500", "US"),
		spaced("case/size-unit-upper", "bytes_sent", "<", "5", "KB"),
		spaced("case/size-unit-mixed", "bytes_sent", "<", "5", "KiB"),
	)

	// Refusals.
	in = append(in,
		wholeText("bad/unknown-metric", "latency < 500ms"),
		wholeText("bad/unknown-percentile", "p96 < 500ms"),
		wholeText("bad/unknown-ttfb", "ttfb_p96 < 500ms"),
		wholeText("bad/no-metric", "< 500ms"),
		wholeText("bad/operator-first", "< p95 500ms"),
		wholeText("bad/not-equal", "p95 != 500ms"),
		wholeText("bad/single-equals", "p95 = 500ms"),
		wholeText("bad/arrow-ge", "p95 => 500ms"),
		wholeText("bad/arrow-le", "p95 =< 500ms"),
		wholeText("bad/double-operator", "p95 << 500ms"),
		wholeText("bad/spaced-operators", "p95 < < 500ms"),
		wholeText("bad/trailing-token", "p95 < 500ms fast"),
		wholeText("bad/two-thresholds", "p95 < 500ms && p99 < 1s"),
		wholeText("bad/negative", "p95 < -5ms"),
		wholeText("bad/plus", "p95 < +5ms"),
		wholeText("bad/exponent", "p95 < 5e3ms"),
		wholeText("bad/nanoseconds", "p95 < 5ns"),
		wholeText("bad/greek-capital-mu", "p95 < 5\u039cs"),
		wholeText("bad/duration-no-unit", "p95 < 500"),
		wholeText("bad/count-unit", "requests > 5ms"),
		wholeText("bad/count-percent", "failed > 5%"),
		wholeText("bad/throughput-unit", "rps >= 10rps"),
		wholeText("bad/rate-no-percent", "error_rate < 0.05"),
		wholeText("bad/rate-word", "error_rate < 5percent"),
	)

	// The texts the builder writes by itself, and the same texts inside an
	// abort object.
	for _, m := range thresholds.Metrics() {
		if _, ok := defaultComparison(m); ok {
			in = append(in, defaultForm("default/"+m, m))
		}
	}
	for _, m := range thresholds.Metrics() {
		if _, ok := defaultComparison(m); ok {
			in = append(in, defaultForm("abort/"+m, m))
		}
	}
	return in
}

// thresholdMessage is a threshold error as a definition problem shows it.
func thresholdMessage(err error) string {
	return strings.TrimPrefix(err.Error(), "thresholds: ")
}

// parseAt parses text and checks it for scope.
func parseAt(text string, scope thresholds.ScopeKind) (thresholds.Threshold, error) {
	th, err := thresholds.Parse(text)
	if err == nil {
		err = th.ValidFor(scope)
	}
	return th, err
}

func generateThresholdForms(t *testing.T) []byte {
	t.Helper()
	inputs := thresholdFormInputs(t)
	rows := make([]thresholdForm, 0, len(inputs))
	for _, in := range inputs {
		row := thresholdForm{ID: in.id, Text: in.text}
		th, err := parseAt(in.text, thresholds.ScopeTest)
		if err != nil {
			row.Message = thresholdMessage(err)
			rows = append(rows, row)
			continue
		}
		if !in.hasParts {
			t.Fatalf("%s: %q parses, so the row needs its parts", in.id, in.text)
		}
		row.OK = true
		row.Metric, row.Kind = ptr(in.metric), ptr(th.Metric.Kind.String())
		row.Operator, row.Number, row.Unit = ptr(in.op), ptr(in.number), ptr(in.unit)
		row.StepOK = th.ValidFor(thresholds.ScopeStep) == nil
		rows = append(rows, row)
	}
	return encodePublished(t, rows)
}

func loadThresholdForms(t *testing.T) []thresholdForm {
	t.Helper()
	var rows []thresholdForm
	dec := json.NewDecoder(bytes.NewReader(readFile(t, thresholdFormsPath)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rows); err != nil {
		t.Fatal(err)
	}
	return rows
}

func TestThresholdFormsUpToDate(t *testing.T) {
	got := generateThresholdForms(t)
	if *update {
		if err := os.WriteFile(thresholdFormsPath, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(thresholdFormsPath)
	if err != nil {
		t.Fatalf("%v (run: %s)", err, updateThresholdForms)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s is stale; run: %s", thresholdFormsPath, updateThresholdForms)
	}
}

func TestThresholdFormsSHA256(t *testing.T) {
	sum := sha256.Sum256(readFile(t, thresholdFormsPath))
	if got := hex.EncodeToString(sum[:]); got != thresholdFormsSHA256 {
		t.Fatalf("sha256 of %s = %s, want %s; update the constant here and in every copy",
			thresholdFormsPath, got, thresholdFormsSHA256)
	}
}

// thresholdProblem parses data and returns its one problem, or ok when
// Parse accepts it.
func thresholdProblem(t *testing.T, data []byte) (p definition.Problem, ok bool) {
	t.Helper()
	_, err := definition.Parse(data)
	if err == nil {
		return definition.Problem{}, true
	}
	var ve *definition.ValidationError
	if !errors.As(err, &ve) || len(ve.Problems) != 1 {
		t.Fatalf("Parse error = %v, want one problem", err)
	}
	return ve.Problems[0], false
}

// wantThreshold checks that Parse accepts data, or reports msg at path.
func wantThreshold(t *testing.T, where string, data []byte, path, msg string) {
	t.Helper()
	p, ok := thresholdProblem(t, data)
	switch {
	case msg == "" && !ok:
		t.Errorf("%s: Parse reports %s, want no problem", where, p)
	case msg != "" && ok:
		t.Errorf("%s: Parse accepts it, want %s: %s", where, path, msg)
	case msg != "" && (p.Path != path || p.Message != msg):
		t.Errorf("%s: Parse reports %s, want %s: %s", where, p, path, msg)
	}
}

func atTest(t *testing.T, th any) []byte {
	return v2doc(t, func(m map[string]any) { m["thresholds"] = []any{th} })
}

func atScenario(t *testing.T, th any) []byte {
	return v2doc(t, func(m map[string]any) { scenario0(m)["thresholds"] = []any{th} })
}

func atStep(t *testing.T, th any) []byte {
	return v2doc(t, func(m map[string]any) { step0(m)["thresholds"] = []any{th} })
}

var thresholdSpace = `[ \t\r\n]*`

// Every row agrees with the thresholds package and with Parse at the test,
// a scenario and a step, in the string and the object form.
func TestThresholdForms(t *testing.T) {
	rows := loadThresholdForms(t)
	ids := map[string]bool{}
	for _, row := range rows {
		if ids[row.ID] {
			t.Errorf("id %s is used twice", row.ID)
		}
		ids[row.ID] = true
		t.Run(row.ID, func(t *testing.T) {
			th, err := parseAt(row.Text, thresholds.ScopeTest)
			if (err == nil) != row.OK {
				t.Fatalf("ok = %v, Parse error = %v", row.OK, err)
			}
			msg, stepMsg := "", ""
			if err != nil {
				msg, stepMsg = thresholdMessage(err), thresholdMessage(err)
				if row.Message != msg {
					t.Errorf("message = %q, want %q", row.Message, msg)
				}
				if row.StepOK {
					t.Error("a refused row has step_ok")
				}
				if row.Metric != nil || row.Kind != nil || row.Operator != nil || row.Number != nil || row.Unit != nil {
					t.Errorf("a refused row has parts: %+v", row)
				}
			} else {
				if row.Message != "" {
					t.Errorf("an accepted row has the message %q", row.Message)
				}
				if serr := th.ValidFor(thresholds.ScopeStep); serr != nil {
					stepMsg = thresholdMessage(serr)
				}
				if row.StepOK != (stepMsg == "") {
					t.Errorf("step_ok = %v, ValidFor(step) message %q", row.StepOK, stepMsg)
				}
				checkThresholdParts(t, row, th)
			}

			// The object form reports a blank expr as missing.
			objectMsg, stepObjectMsg := msg, stepMsg
			if strings.TrimSpace(row.Text) == "" {
				objectMsg, stepObjectMsg = "is required", "is required"
			}
			object := map[string]any{"expr": row.Text}
			wantThreshold(t, "test string", atTest(t, row.Text), testThreshold, msg)
			wantThreshold(t, "test object", atTest(t, object), testThreshold+".expr", objectMsg)
			wantThreshold(t, "scenario string", atScenario(t, row.Text), scenarioThreshold, msg)
			wantThreshold(t, "step string", atStep(t, row.Text), stepThreshold, stepMsg)
			wantThreshold(t, "step object", atStep(t, object), stepThreshold+".expr", stepObjectMsg)
		})
	}
}

// checkThresholdParts checks that an accepted row's parts are the
// threshold th and, with white space around them, the whole text.
func checkThresholdParts(t *testing.T, row thresholdForm, th thresholds.Threshold) {
	t.Helper()
	if row.Metric == nil || row.Kind == nil || row.Operator == nil || row.Number == nil || row.Unit == nil {
		t.Fatalf("an accepted row is missing parts: %+v", row)
	}
	metric, op, number, unit := *row.Metric, *row.Operator, *row.Number, *row.Unit
	if metric != th.Metric.Name || *row.Kind != th.Metric.Kind.String() || op != th.Op.String() {
		t.Errorf("parts %s %s (%s) are not the threshold %s %s (%s)",
			metric, op, *row.Kind, th.Metric.Name, th.Op, th.Metric.Kind)
	}
	if !regexp.MustCompile(`^[0-9]+(\.[0-9]+)?$`).MatchString(number) {
		t.Errorf("number %q is not digits with an optional fraction", number)
	}
	units, _ := thresholds.Units(th.Metric.Kind)
	if unit != "" && !slices.ContainsFunc(units, func(u thresholds.Unit) bool {
		return slices.ContainsFunc(u.Spellings, func(s string) bool { return strings.EqualFold(s, unit) })
	}) {
		t.Errorf("unit %q is not a %s unit", unit, th.Metric.Kind)
	}
	joined := regexp.MustCompile("^" + thresholdSpace + regexp.QuoteMeta(metric) + thresholdSpace +
		regexp.QuoteMeta(op) + thresholdSpace + regexp.QuoteMeta(number+unit) + thresholdSpace + "$")
	if !joined.MatchString(row.Text) {
		t.Errorf("%q is not its parts %q %q %q %q with white space around them", row.Text, metric, op, number, unit)
	}
	again, err := thresholds.Parse(metric + " " + op + " " + number + unit)
	if err != nil {
		t.Fatalf("the parts do not parse: %v", err)
	}
	if again.Metric != th.Metric || again.Op != th.Op || again.Value != th.Value {
		t.Errorf("the parts read as %s, the text as %s", again, th)
	}
}

// The builder's own texts: one default per offered metric, accepted
// everywhere the metric is available, and accepted inside an abort object
// with and without a delay.
func TestThresholdFormsDefaults(t *testing.T) {
	rows := loadThresholdForms(t)
	byID := map[string]thresholdForm{}
	for _, row := range rows {
		byID[row.ID] = row
	}
	var offered, stepOffered []string
	for _, m := range thresholds.Metrics() {
		comparison, ok := defaultComparison(m)
		if !ok {
			for _, prefix := range []string{"default/", "abort/"} {
				if _, has := byID[prefix+m]; has {
					t.Errorf("%s%s is a row, but the builder does not offer %s", prefix, m, m)
				}
			}
			continue
		}
		offered = append(offered, m)
		th, err := thresholds.Parse(m + " " + comparison)
		if err != nil {
			t.Fatalf("default for %s: %v", m, err)
		}
		step := th.ValidFor(thresholds.ScopeStep) == nil
		if step {
			stepOffered = append(stepOffered, m)
		}
		for _, prefix := range []string{"default/", "abort/"} {
			row, has := byID[prefix+m]
			if !has {
				t.Errorf("no row %s%s", prefix, m)
				continue
			}
			if want := m + " " + comparison; row.Text != want || !row.OK || row.StepOK != step {
				t.Errorf("%s = %q ok=%v step_ok=%v, want %q ok=true step_ok=%v", row.ID, row.Text, row.OK, row.StepOK, want, step)
			}
		}
		row := byID["abort/"+m]
		for _, object := range []map[string]any{
			{"expr": row.Text, "abort_on_fail": true, "delay_abort": abortDelay},
			{"expr": row.Text, "abort_on_fail": true},
		} {
			wantThreshold(t, row.ID+" test", atTest(t, object), testThreshold, "")
			wantThreshold(t, row.ID+" scenario", atScenario(t, object), scenarioThreshold, "")
			if step {
				wantThreshold(t, row.ID+" step", atStep(t, object), stepThreshold, "")
			} else {
				wantThreshold(t, row.ID+" step", atStep(t, object), stepThreshold+".expr",
					m+" is not available on a step; use it on the test or a scenario")
			}
		}
	}
	if len(offered) != 35 || len(stepOffered) != 23 {
		t.Errorf("%d metrics offered and %d of them on a step, want 35 and 23", len(offered), len(stepOffered))
	}
	if !byID["default/p95"].OK || byID["default/p95"].Text != "p95 < 500ms" {
		t.Errorf("default/p95 = %+v, want the accepted text \"p95 < 500ms\"", byID["default/p95"])
	}
}
