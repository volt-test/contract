package definition_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/volt-test/contract/definition"
)

var updateUpgrade = flag.Bool("update-upgrade", false, "re-record testdata/upgrade from the current code")

// v1Def builds a v1 definition with one scenario and one step from JSON
// fragments: top-level keys, scenario keys and step keys, each without
// braces ("" for none). The step's request is GET https://x/ unless the
// step keys set one.
func v1Def(top, scenario, step string) string {
	if !strings.Contains(step, `"request"`) {
		step = join(`"request":{"method":"GET","url":"https://x/"}`, step)
	}
	return "{" + join(`"name":"t","virtual_users":1`, top) +
		`,"scenarios":[{` + join(`"name":"s"`, scenario) + `,"steps":[{` + join(`"name":"a"`, step) + `}]}]}`
}

func join(a, b string) string {
	if b == "" {
		return a
	}
	return a + "," + b
}

func upgrade(t *testing.T, in string, opts ...definition.UpgradeOptions) *definition.Upgrade {
	t.Helper()
	var o definition.UpgradeOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	up, err := definition.UpgradeV1([]byte(in), o)
	if err != nil {
		t.Fatalf("UpgradeV1: %v\ninput: %s", err, in)
	}
	return up
}

// out decodes the "2.0" text, keeping number literals.
func out(t *testing.T, up *definition.Upgrade) map[string]any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(up.Definition))
	dec.UseNumber()
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		t.Fatalf("%v\n%s", err, up.Definition)
	}
	return m
}

// at walks a decoded document by keys and indexes, e.g.
// at(m, "scenarios", 0, "steps", 0). It returns nil for a missing value.
func at(v any, path ...any) any {
	for _, p := range path {
		switch k := p.(type) {
		case string:
			m, ok := v.(map[string]any)
			if !ok {
				return nil
			}
			v = m[k]
		case int:
			a, ok := v.([]any)
			if !ok || k >= len(a) {
				return nil
			}
			v = a[k]
		}
	}
	return v
}

func firstStep(m map[string]any) any { return at(m, "scenarios", 0, "steps", 0) }

func hasNote(up *definition.Upgrade, path, code string) bool {
	for _, n := range up.Notes {
		if n.Path == path && n.Code == code {
			return true
		}
	}
	return false
}

func requireNote(t *testing.T, up *definition.Upgrade, path, code string) {
	t.Helper()
	if !hasNote(up, path, code) {
		t.Errorf("no %s note at %q; notes: %v", code, path, noteKeys(up))
	}
}

func requireNoNote(t *testing.T, up *definition.Upgrade, code string) {
	t.Helper()
	for _, n := range up.Notes {
		if n.Code == code {
			t.Errorf("unexpected %s note at %q", code, n.Path)
		}
	}
}

func noteKeys(up *definition.Upgrade) []string {
	var ks []string
	for _, n := range up.Notes {
		ks = append(ks, n.Code+"@"+n.Path)
	}
	return ks
}

// requireParses checks that the upgrade has no problem and Parse accepts
// its text as "2.0".
func requireParses(t *testing.T, up *definition.Upgrade) *definition.Definition {
	t.Helper()
	if len(up.Problems) > 0 {
		t.Fatalf("problems: %v\n%s", up.Problems, up.Definition)
	}
	d, err := definition.Parse(up.Definition)
	if err != nil {
		t.Fatalf("Parse: %v\n%s", err, up.Definition)
	}
	if d.Version() != definition.V2_0 {
		t.Fatalf("version %s", d.Version())
	}
	return d
}

func requireProblem(t *testing.T, up *definition.Upgrade, path string) {
	t.Helper()
	for _, p := range up.Problems {
		if p.Path == path {
			return
		}
	}
	t.Errorf("no problem at %q; problems: %v", path, up.Problems)
}

func eq(t *testing.T, what string, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s = %#v, want %#v", what, got, want)
	}
}

func num(n int) json.Number { return json.Number(strconv.Itoa(n)) }

func TestUpgradeV1VersionAndName(t *testing.T) {
	in := `{"name":"Shop","description":"d","virtual_users":1,"scenarios":[{"name":"s","steps":[{"name":"a","request":{"method":"GET","url":"https://x/"}}]}]}`
	up := upgrade(t, in)
	requireParses(t, up)
	m := out(t, up)
	eq(t, "schema_version", m["schema_version"], "2.0")
	eq(t, "name", m["name"], "Shop")
	eq(t, "description", m["description"], "d")
	eq(t, "name with opts", out(t, upgrade(t, in, definition.UpgradeOptions{Name: "Shop (2.0)"}))["name"], "Shop (2.0)")
	eq(t, "name with blank opts", out(t, upgrade(t, in, definition.UpgradeOptions{Name: "  "}))["name"], "Shop")
	// A declared v1 version upgrades too.
	for _, v := range []string{`1`, `"1"`, `"1.0"`, `null`} {
		up := upgrade(t, strings.Replace(in, `{"name"`, `{"schema_version":`+v+`,"name"`, 1))
		eq(t, "schema_version from "+v, out(t, up)["schema_version"], "2.0")
	}
}

func TestUpgradeV1ConstantLoad(t *testing.T) {
	up := upgrade(t, v1Def(`"duration":"5m","ramp_up":"30s"`, "", ""))
	requireParses(t, up)
	m := out(t, up)
	eq(t, "duration", m["duration"], "5m")
	eq(t, "ramp_up", m["ramp_up"], "30s")
	eq(t, "stop_grace", m["stop_grace"], "0s")
	requireNote(t, up, "stop_grace", "stop_grace")
	requireNoNote(t, up, "duration_unread")

	// v1 read an invalid or non-positive duration as 0: each VU runs once.
	for _, d := range []string{"5", "abc", "0s", "-1m", "1s-3s"} {
		up := upgrade(t, v1Def(`"duration":"`+d+`","ramp_up":"`+d+`"`, "", ""))
		requireParses(t, up)
		m := out(t, up)
		for _, k := range []string{"duration", "ramp_up", "stop_grace"} {
			if _, ok := m[k]; ok {
				t.Errorf("%q: %s written", d, k)
			}
		}
		requireNote(t, up, "duration", "duration_unread")
		requireNote(t, up, "ramp_up", "duration_unread")
		requireNoNote(t, up, "stop_grace")
	}

	// Iteration mode: no duration, no grace, no note.
	up = upgrade(t, v1Def("", "", ""))
	requireParses(t, up)
	if _, ok := out(t, up)["stop_grace"]; ok {
		t.Error("stop_grace written without a duration")
	}
	requireNoNote(t, up, "duration_unread")
}

func TestUpgradeV1StagedLoad(t *testing.T) {
	in := `{"name":"t","virtual_users":50,"duration":"9m","ramp_up":"1m","stages":[{"duration":"1m","target":10},{"duration":"30s","target":0}],
		"scenarios":[{"name":"s","steps":[{"name":"a","request":{"method":"GET","url":"https://x/"}}]}]}`
	up := upgrade(t, in)
	requireParses(t, up)
	m := out(t, up)
	eq(t, "stages", m["stages"], []any{
		map[string]any{"duration": "1m", "target": num(10)},
		map[string]any{"duration": "30s"},
	})
	eq(t, "initial_virtual_users", m["initial_virtual_users"], num(0))
	eq(t, "ramp_down_grace", m["ramp_down_grace"], "0s")
	eq(t, "stop_grace", m["stop_grace"], "0s")
	for _, k := range []string{"virtual_users", "duration", "ramp_up"} {
		if _, ok := m[k]; ok {
			t.Errorf("%s written next to stages", k)
		}
		requireNote(t, up, k, "no_effect")
	}
	for _, k := range []string{"initial_virtual_users", "ramp_down_grace", "stop_grace"} {
		requireNote(t, up, k, k)
	}

	// All-zero targets are not rewritten: v1 ran no virtual user for the
	// stages' length, and so does the upgrade, starting from 0. Parse
	// accepts test-level stages that are all 0.
	in = `{"name":"t","stages":[{"duration":"1m","target":0}],"scenarios":[{"name":"s","steps":[{"name":"a","request":{"method":"GET","url":"https://x/"}}]}]}`
	up = upgrade(t, in)
	d := requireParses(t, up)
	eq(t, "stages kept", d.Stages, []definition.Stage{{Duration: "1m"}})
	eq(t, "initial_virtual_users", *d.InitialVirtualUsers, 0)
}

// TestUpgradeV1ZeroGraceParses: Parse accepts "0s" for stop_grace and
// ramp_down_grace in the constant and staged shapes UpgradeV1 writes.
func TestUpgradeV1ZeroGraceParses(t *testing.T) {
	for _, in := range []string{
		`{"schema_version":"2.0","name":"t","virtual_users":1,"duration":"1m","stop_grace":"0s","scenarios":[{"name":"s","steps":[{"name":"a","request":{"method":"GET","url":"https://x/"}}]}]}`,
		`{"schema_version":"2.0","name":"t","stages":[{"duration":"1m","target":2}],"initial_virtual_users":0,"stop_grace":"0s","ramp_down_grace":"0s","scenarios":[{"name":"s","steps":[{"name":"a","request":{"method":"GET","url":"https://x/"}}]}]}`,
	} {
		if _, err := definition.Parse([]byte(in)); err != nil {
			t.Errorf("Parse: %v\n%s", err, in)
		}
	}
}

func TestUpgradeV1ThinkTime(t *testing.T) {
	up := upgrade(t, v1Def("", `"think_time":"500ms"`, `"think_time":"1s"`))
	requireParses(t, up)
	m := out(t, up)
	eq(t, "scenario think_time", at(m, "scenarios", 0, "think_time"), "500ms")
	eq(t, "step think_time", at(firstStep(m), "think_time"), "1s")

	// 2.0 reads "1s-3s" as a range; v1 read it as 0.
	up = upgrade(t, v1Def("", `"think_time":"1s-3s"`, `"think_time":"0"`))
	requireParses(t, up)
	m = out(t, up)
	if at(m, "scenarios", 0, "think_time") != nil || at(firstStep(m), "think_time") != nil {
		t.Errorf("think_time written:\n%s", up.Definition)
	}
	requireNote(t, up, "scenarios[0].think_time", "duration_unread")
	requireNote(t, up, "scenarios[0].steps[0].think_time", "duration_unread")
}

func TestUpgradeV1HTTPTimeoutAndOptions(t *testing.T) {
	up := upgrade(t, v1Def(`"http_timeout":"10s","http_debug":true`, "", ""))
	requireParses(t, up)
	m := out(t, up)
	eq(t, "http_timeout", m["http_timeout"], "10s")
	eq(t, "http_debug", m["http_debug"], true)
	eq(t, "http", m["http"], map[string]any{"follow_redirects": false, "connect_timeout": "10s", "tls_handshake_timeout": "10s"})
	requireNote(t, up, "http", "v1_http")

	// Both formats use 30s for a timeout that is not a positive duration.
	for _, v := range []string{"abc", "0s", "-5s"} {
		up := upgrade(t, v1Def(`"http_timeout":"`+v+`"`, "", ""))
		requireParses(t, up)
		m := out(t, up)
		if _, ok := m["http_timeout"]; ok {
			t.Errorf("%q: http_timeout written", v)
		}
		requireNote(t, up, "http_timeout", "no_effect")
		eq(t, v+": http", m["http"], map[string]any{"follow_redirects": false, "connect_timeout": "30s", "tls_handshake_timeout": "30s"})
	}
	up = upgrade(t, v1Def("", "", ""))
	eq(t, "default http", out(t, up)["http"], map[string]any{"follow_redirects": false, "connect_timeout": "30s", "tls_handshake_timeout": "30s"})
}

// TestUpgradeV1Redirect: v1 never followed a 3xx, so a 302 validator still
// sees the 302.
func TestUpgradeV1Redirect(t *testing.T) {
	up := upgrade(t, v1Def("", "", `"request":{"method":"GET","url":"https://x/redirect/1"},"validate":[{"name":"redirected","type":"status_code","expected":302}]`))
	d := requireParses(t, up)
	if f := d.HTTP.FollowRedirects; f == nil || *f {
		t.Fatalf("follow_redirects %v", f)
	}
	c := d.Scenarios[0].Steps[0].Checks[0]
	eq(t, "check", c, definition.Check{Name: "redirected", Type: definition.CheckStatus, In: []int{302}})
	eq(t, "fail mode", c.FailMode(), definition.FailFail)
	requireNoNote(t, up, "status_outside_success")
}

func TestUpgradeV1ExpectedStatuses(t *testing.T) {
	up := upgrade(t, v1Def("", "", "")) // a step with no validator
	d := requireParses(t, up)
	want := make([]int, 0, 300)
	for c := 200; c <= 499; c++ {
		want = append(want, c)
	}
	eq(t, "expected_statuses", d.ExpectedStatuses, want)
	requireNote(t, up, "expected_statuses", "expected_statuses")
	if len(d.Scenarios[0].Steps[0].Checks) != 0 {
		t.Errorf("checks on a step without validators: %v", d.Scenarios[0].Steps[0].Checks)
	}
}

func TestUpgradeV1Target(t *testing.T) {
	up := upgrade(t, v1Def(`"target":{"url":"https://x/","idle_timeout":"30s"}`, "", ""))
	requireParses(t, up)
	eq(t, "target", out(t, up)["target"], map[string]any{"url": "https://x/"})
	requireNote(t, up, "target.idle_timeout", "no_effect")

	requireNoNote(t, up, "target_url_missing")

	up = upgrade(t, v1Def(`"target":{"idle_timeout":"30s"}`, "", ""))
	requireParses(t, up)
	if _, ok := out(t, up)["target"]; ok {
		t.Errorf("empty target written:\n%s", up.Definition)
	}
	requireNote(t, up, "target.url", "target_url_missing")
}

// TestUpgradeV1TargetURLMissing: v1 cloud runs refused a test without
// target.url, while 2.0 runs it; the upgrade is still allowed, with a note.
func TestUpgradeV1TargetURLMissing(t *testing.T) {
	for _, top := range []string{"", `"target":{}`, `"target":{"url":""}`, `"target":null`} {
		up := upgrade(t, v1Def(top, "", ""))
		requireParses(t, up)
		requireNote(t, up, "target.url", "target_url_missing")
		for _, n := range up.Notes {
			if n.Code == "target_url_missing" && n.Kind != "converted" {
				t.Errorf("%q: kind %s", top, n.Kind)
			}
		}
	}
}

// TestUpgradeV1JSONWildcard: v1 read [*] in a json extractor's selector as
// part of a key, so the extractor always missed; 2.0 reads it as a
// wildcard. The upgrade is still allowed, with a note.
func TestUpgradeV1JSONWildcard(t *testing.T) {
	for _, sel := range []string{"items[*].id", "$.items[*].id", "a[*].b[*]"} {
		up := upgrade(t, v1Def("", "", `"extract":[{"variable_name":"x","selector":"`+sel+`","type":"json"}]`))
		requireParses(t, up)
		requireNote(t, up, "scenarios[0].steps[0].extract[0].selector", "json_wildcard")
		for _, n := range up.Notes {
			if n.Code == "json_wildcard" && (n.Kind != "converted" || strings.Contains(n.Message, sel)) {
				t.Errorf("%s: note %+v", sel, n)
			}
		}
		eq(t, "selector", at(firstStep(out(t, up)), "extract", 0, "selector"), sel)
	}
	for _, step := range []string{
		`"extract":[{"variable_name":"x","selector":"items[0].id","type":"json"}]`,
		`"extract":[{"variable_name":"x","selector":"$[0].id","type":"json"}]`,
		`"extract":[{"variable_name":"x","selector":"a[*]","type":"header"}]`,
		`"extract":[{"variable_name":"x","selector":"a[*]","type":"regex"}]`,
	} {
		requireNoNote(t, upgrade(t, v1Def("", "", step)), "json_wildcard")
	}
}

// TestUpgradeV1JSONRootIndex: v1 read a json extractor selector that starts
// with $[ as a key name and could not read an array document, so the
// extractor always missed; 2.0 indexes the document. The upgrade is still
// allowed, with a note.
func TestUpgradeV1JSONRootIndex(t *testing.T) {
	for _, tc := range []struct {
		sel      string
		wildcard bool
	}{
		{"$[0].id", false},
		{"$[0]", false},
		{"$[12].a.b[1]", false},
		{"$[*]", true},
		{"$[*].id", true},
		{"$[0].a[*].b", true},
	} {
		up := upgrade(t, v1Def("", "", `"extract":[{"variable_name":"x","selector":"`+tc.sel+`","type":"json"}]`))
		requireParses(t, up)
		const path = "scenarios[0].steps[0].extract[0].selector"
		requireNote(t, up, path, "json_root_index")
		if got := hasNote(up, path, "json_wildcard"); got != tc.wildcard {
			t.Errorf("%s: json_wildcard note %v, want %v", tc.sel, got, tc.wildcard)
		}
		for _, n := range up.Notes {
			if n.Code == "json_root_index" && (n.Kind != "converted" || strings.Contains(n.Message, tc.sel)) {
				t.Errorf("%s: note %+v", tc.sel, n)
			}
		}
		eq(t, "selector", at(firstStep(out(t, up)), "extract", 0, "selector"), tc.sel)
	}
	for _, step := range []string{
		`"extract":[{"variable_name":"x","selector":"$.items[0].id","type":"json"}]`,
		`"extract":[{"variable_name":"x","selector":"items[0].id","type":"json"}]`,
		`"extract":[{"variable_name":"x","selector":"$.a[*]","type":"json"}]`,
		`"extract":[{"variable_name":"x","selector":"$[0]","type":"header"}]`,
		`"extract":[{"variable_name":"x","selector":"$[0]","type":"regex"}]`,
		`"validate":[{"type":"json","selector":"$.a","expected":1}]`,
	} {
		requireNoNote(t, upgrade(t, v1Def("", "", step)), "json_root_index")
	}
}

func TestUpgradeV1TopLevelV1Keys(t *testing.T) {
	const key = "vt-key-0123456789abcdef"
	up := upgrade(t, v1Def(`"weights":[1],"report_type":"json","cloud":true,"api_key":"`+key+`","cloud_timeout":30,"existing_test_id":"e1","skip_lookup":false`, "", ""))
	requireParses(t, up)
	for _, k := range []string{"weights", "report_type", "cloud", "api_key", "cloud_timeout", "existing_test_id", "skip_lookup"} {
		requireNote(t, up, k, "no_effect")
	}
	notes, _ := json.Marshal(up.Notes)
	if bytes.Contains(up.Definition, []byte(key)) || bytes.Contains(up.Definition, []byte(`"api_key"`)) {
		t.Errorf("the API key is in the definition:\n%s", up.Definition)
	}
	if bytes.Contains(notes, []byte(key)) {
		t.Errorf("the API key is in the notes: %s", notes)
	}
}

func TestUpgradeV1Cookies(t *testing.T) {
	cases := []struct {
		scenario string
		want     bool
		note     string
	}{
		{"", false, "cookies_off"},
		{`"auto_handle_cookies":false`, false, ""},
		{`"auto_handle_cookies":true`, true, "cookie_jar"},
	}
	for _, c := range cases {
		up := upgrade(t, v1Def("", c.scenario, ""))
		requireParses(t, up)
		eq(t, c.scenario, at(out(t, up), "scenarios", 0, "auto_handle_cookies"), c.want)
		if c.note != "" {
			requireNote(t, up, "scenarios[0].auto_handle_cookies", c.note)
		} else {
			requireNoNote(t, up, "cookies_off")
			requireNoNote(t, up, "cookie_jar")
		}
	}
}

func TestUpgradeV1DataConfig(t *testing.T) {
	const content = "ZW1haWwKYUBleGFtcGxlLmNvbQo=" // "email\na@example.com\n"
	// The CLI sends this on every scenario; v1 loads nothing without a source.
	for _, dc := range []string{
		`{"data_source":"","data_content":"","data_format":"","has_header":false}`,
		`{"data_format":"csv","mode":"random"}`,
	} {
		up := upgrade(t, v1Def("", `"data_config":`+dc, ""))
		requireParses(t, up)
		if at(out(t, up), "scenarios", 0, "data_config") != nil {
			t.Errorf("%s written", dc)
		}
		requireNote(t, up, "scenarios[0].data_config", "no_effect")
	}

	up := upgrade(t, v1Def("", `"data_config":{"data_content":"`+content+`","data_format":"csv","has_header":true,"mode":"unique","data_download_url":"https://storage.example.com/x.csv"}`, ""))
	requireParses(t, up)
	eq(t, "data_config", at(out(t, up), "scenarios", 0, "data_config"), map[string]any{
		"data_content": content, "data_format": "csv", "has_header": true, "mode": "unique",
	})
	requireNote(t, up, "scenarios[0].data_config.data_download_url", "no_effect")
	requireNoNote(t, up, "data_defaults")

	// v1 read the first row on every iteration without a mode.
	up = upgrade(t, v1Def("", `"data_config":{"data_source":"users.csv","data_format":"csv"}`, ""))
	requireParses(t, up)
	eq(t, "mode", at(out(t, up), "scenarios", 0, "data_config", "mode"), "sequential")
	requireNote(t, up, "scenarios[0].data_config.mode", "data_defaults")

	// v1 refused a source without a csv format: no default is invented.
	up = upgrade(t, v1Def("", `"data_config":{"data_source":"users.csv","mode":"random"}`, ""))
	requireProblem(t, up, "scenarios[0].data_config.data_format")
	up = upgrade(t, v1Def("", `"data_config":{"data_source":"users.json","data_format":"json","mode":"random"}`, ""))
	requireParses(t, up)
	requireNote(t, up, "scenarios[0].data_config.data_format", "data_format_json")
}

func TestUpgradeV1Headers(t *testing.T) {
	up := upgrade(t, v1Def("", "", `"request":{"method":"POST","url":"https://x/","body":"{}","timeout":"2s",
		"header":{"Content-Type":"text/plain","X-Only-Header":"h","accept":"a1"},
		"headers":{"Content-Type":"application/json","X-Only-Headers":"hs","Accept":"a2","Host":"other.example.com"}}`))
	requireParses(t, up)
	req := at(firstStep(out(t, up)), "request").(map[string]any)
	if _, ok := req["header"]; ok {
		t.Error("header written")
	}
	if _, ok := req["timeout"]; ok {
		t.Error("timeout written")
	}
	eq(t, "headers", req["headers"], map[string]any{
		"Content-Type":   "application/json", // headers wins an exact clash
		"X-Only-Header":  "h",
		"X-Only-Headers": "hs",
		"Accept":         "a2", // headers wins a case clash
	})
	rp := "scenarios[0].steps[0].request"
	requireNote(t, up, rp, "header_merged")
	requireNote(t, up, rp+".header.accept", "header_clash")
	requireNote(t, up, rp+".headers.Host", "host_header")
	requireNote(t, up, rp+".timeout", "no_effect")

	// One map alone is no merge, and header alone is read.
	up = upgrade(t, v1Def("", "", `"request":{"method":"GET","url":"https://x/","header":{"A":"1"}}`))
	requireParses(t, up)
	eq(t, "header alone", at(firstStep(out(t, up)), "request", "headers"), map[string]any{"A": "1"})
	requireNoNote(t, up, "header_merged")

	// A v1 null header value is sent as an empty value.
	up = upgrade(t, v1Def("", "", `"request":{"method":"GET","url":"https://x/","headers":{"A":null}}`))
	requireParses(t, up)
	eq(t, "null value", at(firstStep(out(t, up)), "request", "headers"), map[string]any{"A": ""})
}

func TestUpgradeV1Validators(t *testing.T) {
	up := upgrade(t, v1Def("", "", `"validate":[
		{"name":"ok","type":"status_code","expected":200},
		{"name":"id","type":"json","selector":"$.id","expected":1234567890123456789},
		{"name":"price","type":"json","selector":"$.price","expected":19.90},
		{"name":"count","type":"json","selector":"$.count","expected":"42"},
		{"name":"flag","type":"json","selector":"$.flag","expected":true},
		{"name":"word","type":"json","selector":"$.word","expected":"done"},
		{"name":"nothing","type":"json","selector":"$.gone","expected":null},
		{"name":"absent","type":"json","selector":"$.gone"},
		{"name":"ct","type":"header","selector":"Content-Type","expected":"application/json"}]`))
	d := requireParses(t, up)
	checks := d.Scenarios[0].Steps[0].Checks
	num := func(s string) *definition.Scalar { v := definition.NumberScalar(json.Number(s)); return &v }
	str := func(s string) *definition.Scalar { v := definition.StringScalar(s); return &v }
	yes := definition.BoolScalar(true)
	eq(t, "checks", checks, []definition.Check{
		{Name: "ok", Type: definition.CheckStatus, In: []int{200}},
		{Name: "id", Type: definition.CheckJSON, Selector: "$.id", Equals: num("1234567890123456789"), OnFail: definition.FailFail},
		{Name: "price", Type: definition.CheckJSON, Selector: "$.price", Equals: num("19.90"), OnFail: definition.FailFail},
		{Name: "count", Type: definition.CheckJSON, Selector: "$.count", Equals: str("42"), OnFail: definition.FailFail},
		{Name: "flag", Type: definition.CheckJSON, Selector: "$.flag", Equals: &yes, OnFail: definition.FailFail},
		{Name: "word", Type: definition.CheckJSON, Selector: "$.word", Equals: str("done"), OnFail: definition.FailFail},
		{Name: "nothing", Type: definition.CheckJSON, Selector: "$.gone", Is: "null", OnFail: definition.FailFail},
		{Name: "absent", Type: definition.CheckJSON, Selector: "$.gone", Is: "null", OnFail: definition.FailFail},
		{Name: "ct", Type: definition.CheckHeader, Selector: "Content-Type", Equals: str("application/json"), OnFail: definition.FailFail},
	})
	// The literal is kept byte for byte in the text.
	if !bytes.Contains(up.Definition, []byte(`"equals": 1234567890123456789,`)) || !bytes.Contains(up.Definition, []byte(`"equals": 19.90,`)) {
		t.Errorf("number literals changed:\n%s", up.Definition)
	}
	vp := func(k int) string { return "scenarios[0].steps[0].validate[" + strconv.Itoa(k) + "]" }
	for k := range checks {
		requireNote(t, up, vp(k), "validate_to_check")
	}
	for _, k := range []int{1, 2, 3, 4} {
		requireNote(t, up, vp(k), "json_equals_strict")
	}
	for _, k := range []int{0, 5, 6, 7, 8} {
		if hasNote(up, vp(k), "json_equals_strict") {
			t.Errorf("json_equals_strict at %s", vp(k))
		}
	}
	requireNote(t, up, vp(6), "json_null_expected")
	requireNote(t, up, vp(7), "json_null_expected")
	for _, n := range up.Notes {
		if n.Code == "validate_to_check" && n.Path == vp(8) && !strings.Contains(n.Message, "repeated header") {
			t.Errorf("header note does not explain repeated headers: %s", n.Message)
		}
	}
}

func TestUpgradeV1StatusEdgeCases(t *testing.T) {
	up := upgrade(t, v1Def("", "", `"validate":[{"name":"down","type":"status_code","expected":503},{"name":"frac","type":"status_code","expected":200.5}]`))
	d := requireParses(t, up)
	checks := d.Scenarios[0].Steps[0].Checks
	eq(t, "503", checks[0].In, []int{503})
	eq(t, "200.5", checks[1].In, []int{200})
	requireNote(t, up, "scenarios[0].steps[0].validate[0]", "status_outside_success")
	requireNote(t, up, "scenarios[0].steps[0].validate[1]", "status_code_integer")
}

// TestUpgradeV1ValidatorProblems: what v1 cloud refused, or 2.0 cannot
// express, is a problem at the validator, and the check is left out.
func TestUpgradeV1ValidatorProblems(t *testing.T) {
	cases := []struct{ validator, path string }{
		{`{"name":"x","type":"bogus","expected":1}`, ".type"},
		{`{"name":"x","type":"","expected":1}`, ".type"},
		{`{"name":"x","type":"status_code","expected":"200"}`, ".expected"},
		{`{"name":"x","type":"status_code"}`, ".expected"},
		{`{"name":"x","type":"status_code","expected":1e300}`, ".expected"},
		{`{"name":"x","type":"header","selector":"A","expected":5}`, ".expected"},
		{`{"name":"x","type":"header","selector":"A"}`, ".expected"},
		{`{"name":"x","type":"json","selector":"$.a","expected":{"b":1}}`, ".expected"},
		{`{"name":"x","type":"json","selector":"$.a","expected":[1]}`, ".expected"},
	}
	for _, c := range cases {
		up := upgrade(t, v1Def("", "", `"validate":[`+c.validator+`]`))
		requireProblem(t, up, "scenarios[0].steps[0].validate[0]"+c.path)
		if at(firstStep(out(t, up)), "checks") != nil {
			t.Errorf("%s: check written", c.validator)
		}
		for _, p := range up.Problems {
			if strings.Contains(p.Message, `"200"`) || strings.Contains(p.Message, "bogus") {
				t.Errorf("problem echoes a value: %v", p)
			}
		}
	}
}

func TestUpgradeV1NameDedup(t *testing.T) {
	up := upgrade(t, v1Def("", "", `"extract":[{"variable_name":"t","selector":"$.t","type":"json"}],"validate":[
		{"name":"ok","type":"status_code","expected":200},
		{"name":"ok","type":"status_code","expected":201},
		{"type":"status_code","expected":200},
		{"type":"status_code","expected":200},
		{"name":"extract t","type":"header","selector":"A","expected":"b"}]`))
	d := requireParses(t, up)
	var labels []string
	for _, c := range d.Scenarios[0].Steps[0].Checks {
		labels = append(labels, c.Label())
	}
	eq(t, "labels", labels, []string{"ok", "ok (2)", "status in [200]", "status in [200] (2)", "extract t (2)"})
	for _, k := range []int{1, 3, 4} {
		requireNote(t, up, "scenarios[0].steps[0].validate["+strconv.Itoa(k)+"]", "name_deduped")
	}
}

func TestUpgradeV1Extract(t *testing.T) {
	up := upgrade(t, v1Def("", "", `"extract":[
		{"variable_name":"tok","selector":"data.token","type":"json"},
		{"variable_name":"csrf","selector":"name=\"csrf\" value=\"([^\"]+)\"","type":"regex"},
		{"variable_name":"loc","selector":"Location","type":"header"},
		{"variable_name":"sid","selector":"sid","type":"cookie"},
		{"variable_name":"h","selector":"a.next","attribute":"href","type":"html"}]`))
	d := requireParses(t, up)
	for k, e := range d.Scenarios[0].Steps[0].Extract {
		if !e.Required || e.OnFail != definition.FailFail || e.Pick != "" {
			t.Errorf("extract[%d] = %+v", k, e)
		}
		requireNote(t, up, "scenarios[0].steps[0].extract["+strconv.Itoa(k)+"]", "extract_required")
	}
	eq(t, "selector", d.Scenarios[0].Steps[0].Extract[0].Selector, "data.token")
	eq(t, "attribute", d.Scenarios[0].Steps[0].Extract[4].Attribute, "href")
	requireNote(t, up, "scenarios[0].steps[0].extract[0]", "extract_json_values")
	if hasNote(up, "scenarios[0].steps[0].extract[1]", "extract_json_values") {
		t.Error("extract_json_values on a regex extractor")
	}

	up = upgrade(t, v1Def("", "", `"extract":[{"variable_name":"x","selector":"y","type":"xpath"}]`))
	requireProblem(t, up, "scenarios[0].steps[0].extract[0].type")

	// One variable extracted twice gives two required extractors with the
	// same label, which Parse refuses; it is reported, not renamed.
	up = upgrade(t, v1Def("", "", `"extract":[{"variable_name":"x","selector":"A","type":"header"},{"variable_name":"x","selector":"B","type":"header"}]`))
	if len(up.Problems) == 0 {
		t.Errorf("no problem for a variable extracted twice:\n%s", up.Definition)
	}
	for _, p := range up.Problems {
		if !strings.HasPrefix(p.Path, "scenarios[0].steps[0].extract[1]") {
			t.Errorf("problem %v", p)
		}
	}
}

func TestUpgradeV1BodyCap(t *testing.T) {
	for _, step := range []string{
		`"validate":[{"type":"json","selector":"$.a","expected":1}]`,
		`"extract":[{"variable_name":"x","selector":"$.a","type":"json"}]`,
		`"extract":[{"variable_name":"x","selector":"(a)","type":"regex"}]`,
		`"extract":[{"variable_name":"x","selector":"p","type":"html"}]`,
	} {
		requireNote(t, upgrade(t, v1Def("", "", step)), "", "body_cap")
	}
	for _, step := range []string{
		`"validate":[{"type":"header","selector":"A","expected":"b"},{"type":"status_code","expected":200}]`,
		`"extract":[{"variable_name":"x","selector":"A","type":"header"},{"variable_name":"y","selector":"c","type":"cookie"}]`,
	} {
		requireNoNote(t, upgrade(t, v1Def("", "", step)), "body_cap")
	}
	if bytes.Contains(upgrade(t, v1Def("", "", `"validate":[{"type":"json","selector":"$.a","expected":1}]`)).Definition, []byte("max_body_size")) {
		t.Error("max_body_size written")
	}
}

func TestUpgradeV1Templates(t *testing.T) {
	for _, step := range []string{
		`"request":{"method":"GET","url":"https://x/${id}"}`,
		`"request":{"method":"POST","url":"https://x/","body":"{\"a\":\"${a}\"}"}`,
		`"request":{"method":"GET","url":"https://x/","headers":{"Authorization":"Bearer ${token}"}}`,
	} {
		requireNote(t, upgrade(t, v1Def("", "", step)), "", "template_refs")
	}
	requireNoNote(t, upgrade(t, v1Def("", "", "")), "template_refs")
}

func TestUpgradeV1ThresholdsAndRegions(t *testing.T) {
	in := v1Def(`"region_config":[{"region":"us-east-1","weight":100}]`, "", "")
	up := upgrade(t, in, definition.UpgradeOptions{Thresholds: []string{"p95 < 412ms", "error_rate < 1%"}})
	requireParses(t, up)
	m := out(t, up)
	eq(t, "thresholds", m["thresholds"], []any{"p95 < 412ms", "error_rate < 1%"})
	eq(t, "kept region_config", m["region_config"], []any{map[string]any{"region": "us-east-1", "weight": num(100)}})

	up = upgrade(t, in, definition.UpgradeOptions{RegionConfig: []definition.RegionWeight{{Region: "eu-west-2", Weight: 60}, {Region: "us-east-1", Weight: 40}}})
	eq(t, "replaced region_config", out(t, up)["region_config"], []any{
		map[string]any{"region": "eu-west-2", "weight": num(60)},
		map[string]any{"region": "us-east-1", "weight": num(40)},
	})

	up = upgrade(t, in, definition.UpgradeOptions{Thresholds: []string{"p95 < 1s", "p95 <<< soon"}})
	requireProblem(t, up, "thresholds[1]")
	if len(up.Problems) != 1 {
		t.Errorf("problems %v", up.Problems)
	}
}

func TestUpgradeV1ReportsProblems(t *testing.T) {
	// A relative URL and a selector the engine does not read: reported, not fixed.
	up := upgrade(t, v1Def("", "", `"request":{"method":"GET","url":"/cart"},"validate":[{"name":"x","type":"json","selector":"$.items[?(@.id)]","expected":1}]`))
	requireProblem(t, up, "scenarios[0].steps[0].request.url")
	requireProblem(t, up, "scenarios[0].steps[0].checks[0].selector")
	eq(t, "url kept", at(firstStep(out(t, up)), "request", "url"), "/cart")
}

func TestUpgradeV1DroppedKeys(t *testing.T) {
	in := `{"name":"t","virtual_users":1,"surprise":1,"thresholds":["p95 < 1s"],"description":5,
		"target":{"url":"https://x/","base_url":"https://y/","extra":true},
		"scenarios":[{"name":"s","run_once":true,"mystery":{},"steps":[{"name":"a","checks":[],"follow_redirects":true,
			"request":{"method":"GET","url":"https://x/","body_type":"json","odd key":1},
			"extract":[{"variable_name":"v","selector":"$.v","type":"json","pick":"all","note":"x"}],
			"validate":[{"type":"status_code","expected":200,"on_fail":"x"}]}]}]}`
	up := upgrade(t, in)
	requireParses(t, up)
	for _, c := range []struct{ path, code string }{
		{"surprise", "unknown_key"},
		{"thresholds", "no_effect"},
		{"description", "wrong_type"},
		{"target.base_url", "no_effect"},
		{"target.extra", "unknown_key"},
		{"scenarios[0].run_once", "no_effect"},
		{"scenarios[0].mystery", "unknown_key"},
		{"scenarios[0].steps[0].checks", "no_effect"},
		{"scenarios[0].steps[0].follow_redirects", "no_effect"},
		{"scenarios[0].steps[0].request.body_type", "no_effect"},
		{`scenarios[0].steps[0].request["odd key"]`, "unknown_key"},
		{"scenarios[0].steps[0].extract[0].pick", "no_effect"},
		{"scenarios[0].steps[0].extract[0].note", "unknown_key"},
		{"scenarios[0].steps[0].validate[0].on_fail", "unknown_key"},
	} {
		requireNote(t, up, c.path, c.code)
	}
	m := out(t, up)
	if _, ok := m["thresholds"]; ok {
		t.Error("v1 thresholds carried over")
	}
	if at(m, "scenarios", 0, "run_once") != nil {
		t.Error("run_once carried over")
	}
}

// TestUpgradeV1OmittedKeys: past the recorder's cap, one omitted_keys note
// stands for the dropped keys it does not name.
func TestUpgradeV1OmittedKeys(t *testing.T) {
	keys := func(n int) string {
		var b strings.Builder
		for i := 0; i < n; i++ {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(`"k` + strconv.Itoa(i) + `":1`)
		}
		return b.String()
	}
	count := func(up *definition.Upgrade, code string) int {
		n := 0
		for _, nt := range up.Notes {
			if nt.Code == code {
				n++
			}
		}
		return n
	}
	up := upgrade(t, v1Def(keys(definition.MaxKeptForTest), "", ""))
	eq(t, "unknown_key notes", count(up, "unknown_key"), definition.MaxKeptForTest)
	requireNoNote(t, up, "omitted_keys")

	up = upgrade(t, v1Def(keys(definition.MaxKeptForTest+1), "", ""))
	requireParses(t, up)
	eq(t, "unknown_key notes", count(up, "unknown_key"), definition.MaxKeptForTest)
	eq(t, "omitted_keys notes", count(up, "omitted_keys"), 1)
	requireNote(t, up, "", "omitted_keys")
	for _, n := range up.Notes {
		if n.Code == "omitted_keys" && (n.Kind != "dropped" || strings.Contains(n.Message, "k1000")) {
			t.Errorf("note %+v", n)
		}
	}
}

// TestUpgradeV1ExpectedStatusesOneLine: the text writes expected_statuses
// on one line and every other value as the indented encoder does.
func TestUpgradeV1ExpectedStatusesOneLine(t *testing.T) {
	codes := make([]string, 0, 300)
	for c := 200; c <= 499; c++ {
		codes = append(codes, strconv.Itoa(c))
	}
	line := `  "expected_statuses": [` + strings.Join(codes, ", ") + `],` + "\n"
	// The key also appears in a name, a body, a header key and a header
	// value, which stay as they are.
	in := v1Def(`"target":{"url":"https://x/"}`, `"description":"\"expected_statuses\": [1, 2]"`,
		`"request":{"method":"POST","url":"https://x/","body":"{\n  \"expected_statuses\": [\n    1\n  ]\n}","headers":{"expected_statuses":"[1,\n 2]","Content-Type":"application/json"}}`)
	in = strings.Replace(in, `"name":"t"`, `"name":"expected_statuses: [200]"`, 1)
	up := upgrade(t, in)
	requireParses(t, up)
	text := string(up.Definition)
	if strings.Count(text, line) != 1 {
		t.Fatalf("expected_statuses is not on one line:\n%s", text)
	}
	if n := strings.Count(text, "\n  \"expected_statuses\""); n != 1 {
		t.Errorf("%d top-level expected_statuses keys", n)
	}
	m := out(t, up)
	eq(t, "name", m["name"], "expected_statuses: [200]")
	eq(t, "description", at(m, "scenarios", 0, "description"), `"expected_statuses": [1, 2]`)
	eq(t, "body", at(firstStep(m), "request", "body"), "{\n  \"expected_statuses\": [\n    1\n  ]\n}")
	eq(t, "header", at(firstStep(m), "request", "headers", "expected_statuses"), "[1,\n 2]")
}

func TestUpgradeV1Errors(t *testing.T) {
	base := v1Def("", "", "")
	for _, v := range []string{`"2.0"`, `"9.0"`, `"2.5"`} {
		in := strings.Replace(base, `{"name"`, `{"schema_version":`+v+`,"name"`, 1)
		if _, err := definition.UpgradeV1([]byte(in), definition.UpgradeOptions{}); !errors.Is(err, definition.ErrNotV1) {
			t.Errorf("schema_version %s: err %v, want ErrNotV1", v, err)
		}
	}
	// Parse's errors.
	for _, in := range []string{``, `[]`, `{"name":`, `{"schema_version":"x"}`, `{"name":"t","virtual_users":"ten","scenarios":[]}`} {
		_, err := definition.UpgradeV1([]byte(in), definition.UpgradeOptions{})
		_, perr := definition.Parse([]byte(in))
		if err == nil || perr == nil || err.Error() != perr.Error() {
			t.Errorf("%q: err %v, Parse err %v", in, err, perr)
		}
	}
	// A type problem in a field the cloud engine reads.
	_, err := definition.UpgradeV1([]byte(v1Def("", "", `"request":{"method":"GET","url":"https://x/","headers":{"A":["sekret-value"]}}`)), definition.UpgradeOptions{})
	var ve *definition.ValidationError
	if !errors.As(err, &ve) || len(ve.Problems) != 1 || ve.Problems[0].Path != "scenarios[0].steps[0].request.headers.A" {
		t.Fatalf("err %v", err)
	}
	if strings.Contains(err.Error(), "sekret") {
		t.Errorf("error echoes the value: %v", err)
	}
	_, err = definition.UpgradeV1([]byte(v1Def("", `"data_config":{"data_source":"a.csv","data_download_url":5}`, "")), definition.UpgradeOptions{})
	if !errors.As(err, &ve) {
		t.Errorf("data_download_url type problem: err %v", err)
	}
}

// TestUpgradeV1DuplicateKeys: with repeated and case-variant keys the
// upgrade reads the value Parse reads.
func TestUpgradeV1DuplicateKeys(t *testing.T) {
	// validate twice: the second wins.
	up := upgrade(t, v1Def("", "", `"validate":[{"name":"first","type":"status_code","expected":200}],"validate":[{"name":"second","type":"json","selector":"$.id","expected":98765432109876543210}]`))
	d := requireParses(t, up)
	eq(t, "checks", len(d.Scenarios[0].Steps[0].Checks), 1)
	eq(t, "winner", d.Scenarios[0].Steps[0].Checks[0].Name, "second")
	eq(t, "literal", d.Scenarios[0].Steps[0].Checks[0].Equals.Number(), json.Number("98765432109876543210"))

	// Validate after validate: the later key wins whatever its case.
	up = upgrade(t, v1Def("", "", `"validate":[{"name":"lower","type":"json","selector":"$.a","expected":1}],"Validate":[{"name":"upper","type":"json","selector":"$.a","Expected":12345678901234567891}]`))
	d = requireParses(t, up)
	p := mustParse(t, []byte(v1Def("", "", `"validate":[{"name":"lower","type":"json","selector":"$.a","expected":1}],"Validate":[{"name":"upper","type":"json","selector":"$.a","Expected":12345678901234567891}]`)))
	eq(t, "winner", d.Scenarios[0].Steps[0].Checks[0].Name, p.Scenarios[0].Steps[0].Validate[0].Name)
	eq(t, "literal", d.Scenarios[0].Steps[0].Checks[0].Equals.Number(), json.Number("12345678901234567891"))

	// Repeated expected inside one validator: the last one, as written.
	up = upgrade(t, v1Def("", "", `"validate":[{"type":"json","selector":"$.a","expected":"x","EXPECTED":1.50}]`))
	d = requireParses(t, up)
	eq(t, "literal", d.Scenarios[0].Steps[0].Checks[0].Equals.Number(), json.Number("1.50"))

	// header with a later null: Parse reads no header map, so no merge.
	in := v1Def("", "", `"request":{"method":"GET","url":"https://x/","header":{"A":"1"},"header":null,"headers":{"B":"2"}}`)
	if p := mustParse(t, []byte(in)); p.Scenarios[0].Steps[0].Request.Header != nil {
		t.Fatalf("Parse kept header: %v", p.Scenarios[0].Steps[0].Request.Header)
	}
	up = upgrade(t, in)
	requireParses(t, up)
	eq(t, "headers", at(firstStep(out(t, up)), "request", "headers"), map[string]any{"B": "2"})
	requireNoNote(t, up, "header_merged")
}

func TestUpgradeV1NoHTMLEscaping(t *testing.T) {
	up := upgrade(t, v1Def("", "", `"request":{"method":"POST","url":"https://x/?a=1&b=<2>","body":"<p>&amp; \\u0026</p>","headers":{"X":"a&b<c>"}},
		"validate":[{"name":"<n>&","type":"header","selector":"X","expected":"<&>"}]`))
	requireParses(t, up)
	for _, want := range []string{
		`"url": "https://x/?a=1&b=<2>"`,
		`"body": "<p>&amp; \\u0026</p>"`,
		`"X": "a&b<c>"`,
		`"name": "<n>&"`,
		`"equals": "<&>"`,
	} {
		if !bytes.Contains(up.Definition, []byte(want)) {
			t.Errorf("missing %s in\n%s", want, up.Definition)
		}
	}
	if bytes.Contains(up.Definition, []byte(`\u0026"`)) || bytes.Contains(up.Definition, []byte(`\u003c`)) {
		t.Errorf("HTML escapes left:\n%s", up.Definition)
	}
	if bytes.HasSuffix(up.Definition, []byte("\n")) || !bytes.HasPrefix(up.Definition, []byte("{\n  \"schema_version\": \"2.0\",\n")) {
		t.Errorf("not 2-space indented without a trailing newline:\n%q", up.Definition)
	}
}

func TestUpgradeV1Deterministic(t *testing.T) {
	in := v1Def(`"weights":[1],"bogus":1`, "", `"request":{"method":"GET","url":"https://x/","header":{"a":"1","B":"2","c":"3","D":"4"},"headers":{"A":"5","b":"6","Host":"h"}}`)
	first := upgrade(t, in)
	for i := 0; i < 20; i++ {
		again := upgrade(t, in)
		if !bytes.Equal(again.Definition, first.Definition) || !reflect.DeepEqual(again.Notes, first.Notes) || !reflect.DeepEqual(again.Problems, first.Problems) {
			t.Fatalf("run %d differs", i)
		}
	}
}

// TestUpgradeV1NoteOrder: notes come in document order, then by code.
func TestUpgradeV1NoteOrder(t *testing.T) {
	up := upgrade(t, v1Def(`"duration":"1m"`, "", `"validate":[{"type":"json","selector":"$.a","expected":1}]`))
	var got []string
	for _, n := range up.Notes {
		got = append(got, n.Path+" "+n.Code)
	}
	eq(t, "order", got, []string{
		"stop_grace stop_grace",
		"http v1_http",
		"expected_statuses expected_statuses",
		"target.url target_url_missing",
		"scenarios[0].auto_handle_cookies cookies_off",
		"scenarios[0].steps[0].validate[0] json_equals_strict",
		"scenarios[0].steps[0].validate[0] validate_to_check",
		" body_cap",
	})
	for _, n := range up.Notes {
		if n.Message == "" || (n.Kind != "converted" && n.Kind != "dropped" && n.Kind != "added") {
			t.Errorf("note %+v", n)
		}
	}
}

// auditRow is one difference between how the v1 cloud engine and a "2.0"
// definition run a test, and how UpgradeV1 handles it: written (the v1
// behaviour is written explicitly), noted, or reporting-only (it changes
// no request and no success decision, so nothing is written).
type auditRow struct {
	difference string
	handling   string
	in         string
	check      func(t *testing.T, m map[string]any, up *definition.Upgrade)
}

func TestUpgradeV1DefaultsAudit(t *testing.T) {
	stepPath := "scenarios[0].steps[0]"
	noExtraHTTP := func(t *testing.T, m map[string]any, _ *definition.Upgrade) {
		t.Helper()
		eq(t, "http", m["http"], map[string]any{"follow_redirects": false, "connect_timeout": "30s", "tls_handshake_timeout": "30s"})
		for _, k := range []string{"tls", "load", "cookies", "vars"} {
			if _, ok := m[k]; ok {
				t.Errorf("%s written", k)
			}
		}
	}
	rows := []auditRow{
		{"success status range: v1 200-499, 2.0 default 200-399", "written", v1Def("", "", ""),
			func(t *testing.T, m map[string]any, up *definition.Upgrade) {
				codes := m["expected_statuses"].([]any)
				eq(t, "range", []any{codes[0], codes[len(codes)-1], len(codes)}, []any{num(200), num(499), 300})
			}},
		{"redirects: v1 never follows, 2.0 follows by default", "written", v1Def("", "", ""),
			func(t *testing.T, m map[string]any, _ *definition.Upgrade) {
				eq(t, "follow_redirects", at(m, "http", "follow_redirects"), false)
			}},
		{"connect timeout: v1 bounded by the request timeout, 2.0 10s", "written", v1Def(`"http_timeout":"45s"`, "", ""),
			func(t *testing.T, m map[string]any, _ *definition.Upgrade) {
				eq(t, "connect_timeout", at(m, "http", "connect_timeout"), "45s")
			}},
		{"TLS handshake timeout: v1 bounded by the request timeout, 2.0 10s", "written", v1Def("", "", ""),
			func(t *testing.T, m map[string]any, _ *definition.Upgrade) {
				eq(t, "tls_handshake_timeout", at(m, "http", "tls_handshake_timeout"), "30s")
			}},
		{"stop grace: v1 cuts at the duration's end, 2.0 waits 30s", "written", v1Def(`"duration":"1m"`, "", ""),
			func(t *testing.T, m map[string]any, _ *definition.Upgrade) {
				eq(t, "stop_grace", m["stop_grace"], "0s")
			}},
		{"staged start and ramp-down: v1 starts at 0 and removes at once, 2.0 starts at 1 and waits 30s", "written",
			`{"name":"t","stages":[{"duration":"1m","target":5},{"duration":"1m","target":1}],"scenarios":[{"name":"s","steps":[{"name":"a","request":{"method":"GET","url":"https://x/"}}]}]}`,
			func(t *testing.T, m map[string]any, _ *definition.Upgrade) {
				eq(t, "graces", []any{m["initial_virtual_users"], m["ramp_down_grace"], m["stop_grace"]}, []any{num(0), "0s", "0s"})
			}},
		{"cookies: v1 off by default, 2.0 on", "written", v1Def("", "", ""),
			func(t *testing.T, m map[string]any, _ *definition.Upgrade) {
				eq(t, "auto_handle_cookies", at(m, "scenarios", 0, "auto_handle_cookies"), false)
			}},
		{"invalid durations: v1 reads 0, 2.0 refuses or reads a range", "written", v1Def(`"duration":"5 minutes"`, `"think_time":"1s-2s"`, ""),
			func(t *testing.T, m map[string]any, up *definition.Upgrade) {
				if m["duration"] != nil || at(m, "scenarios", 0, "think_time") != nil {
					t.Error("unread durations written")
				}
			}},
		{"request headers: the backend merges header into headers, the engine sends one value", "written",
			v1Def("", "", `"request":{"method":"GET","url":"https://x/","header":{"A":"1"},"headers":{"B":"2"}}`),
			func(t *testing.T, m map[string]any, _ *definition.Upgrade) {
				eq(t, "headers", at(firstStep(m), "request", "headers"), map[string]any{"A": "1", "B": "2"})
			}},
		{"request timeout: v1 cloud ignores it, 2.0 applies it", "written",
			v1Def("", "", `"request":{"method":"GET","url":"https://x/","timeout":"1ms"}`),
			func(t *testing.T, m map[string]any, up *definition.Upgrade) {
				if at(firstStep(m), "request", "timeout") != nil {
					t.Error("timeout written")
				}
				requireNote(t, up, stepPath+".request.timeout", "no_effect")
			}},
		{"target.idle_timeout: v1 cloud ignores it (90s), 2.0 applies it", "written", v1Def(`"target":{"url":"https://x/","idle_timeout":"1s"}`, "", ""),
			func(t *testing.T, m map[string]any, _ *definition.Upgrade) {
				eq(t, "target", m["target"], map[string]any{"url": "https://x/"})
			}},
		{"Host header: v1 sends the URL's host, 2.0 sends the header", "written",
			v1Def("", "", `"request":{"method":"GET","url":"https://x/","headers":{"Host":"y"}}`),
			func(t *testing.T, m map[string]any, up *definition.Upgrade) {
				if at(firstStep(m), "request", "headers") != nil {
					t.Error("Host written")
				}
				requireNote(t, up, stepPath+".request.headers.Host", "host_header")
			}},
		{"validators: v1 stops at the first failure and fails the request, 2.0 evaluates every check by on_fail", "written",
			v1Def("", "", `"validate":[{"type":"json","selector":"$.a","expected":1},{"type":"header","selector":"A","expected":"b"}]`),
			func(t *testing.T, m map[string]any, _ *definition.Upgrade) {
				eq(t, "on_fail", []any{at(firstStep(m), "checks", 0, "on_fail"), at(firstStep(m), "checks", 1, "on_fail")}, []any{"fail", "fail"})
			}},
		{"extractor miss: v1 fails the request, a 2.0 extractor never fails unless required", "written",
			v1Def("", "", `"extract":[{"variable_name":"v","selector":"A","type":"header"}]`),
			func(t *testing.T, m map[string]any, _ *definition.Upgrade) {
				eq(t, "required", []any{at(firstStep(m), "extract", 0, "required"), at(firstStep(m), "extract", 0, "on_fail")}, []any{true, "fail"})
			}},
		{"data mode: v1 reads the first row without one, 2.0 needs one", "written",
			v1Def("", `"data_config":{"data_source":"a.csv","data_format":"csv"}`, ""),
			func(t *testing.T, m map[string]any, up *definition.Upgrade) {
				eq(t, "mode", at(m, "scenarios", 0, "data_config", "mode"), "sequential")
				requireNote(t, up, "scenarios[0].data_config.mode", "data_defaults")
			}},
		{"json validator equality: v1 coerces strings and compares through float64, 2.0 is exact", "noted",
			v1Def("", "", `"validate":[{"type":"json","selector":"$.a","expected":42}]`),
			func(t *testing.T, _ map[string]any, up *definition.Upgrade) {
				requireNote(t, up, stepPath+".validate[0]", "json_equals_strict")
			}},
		{"header validator: v1 reads the first value and a missing header equals \"\", 2.0 any value and missing fails", "noted",
			v1Def("", "", `"validate":[{"type":"header","selector":"A","expected":""}]`),
			func(t *testing.T, _ map[string]any, up *definition.Upgrade) {
				requireNote(t, up, stepPath+".validate[0]", "validate_to_check")
			}},
		{"response bodies: v1 reads them whole, 2.0 keeps 1 MiB", "noted",
			v1Def("", "", `"extract":[{"variable_name":"v","selector":"$.a","type":"json"}]`),
			func(t *testing.T, m map[string]any, up *definition.Upgrade) {
				requireNote(t, up, "", "body_cap")
				if at(m, "http", "max_body_size") != nil {
					t.Error("max_body_size written")
				}
			}},
		{"status validator outside 200-499: v1 fails the request anyway, a 2.0 status check decides", "noted",
			v1Def("", "", `"validate":[{"type":"status_code","expected":500}]`),
			func(t *testing.T, _ map[string]any, up *definition.Upgrade) {
				requireNote(t, up, stepPath+".validate[0]", "status_outside_success")
			}},
		{"kept cookies: v1 sends every cookie, 2.0 applies jar rules", "noted", v1Def("", `"auto_handle_cookies":true`, ""),
			func(t *testing.T, _ map[string]any, up *definition.Upgrade) {
				requireNote(t, up, "scenarios[0].auto_handle_cookies", "cookie_jar")
			}},
		{"templates: v1 renders an unset ${x} as \"\" without built-ins, 2.0 sends it as written with built-ins", "noted",
			v1Def("", "", `"request":{"method":"GET","url":"https://x/${uuid}"}`),
			func(t *testing.T, _ map[string]any, up *definition.Upgrade) { requireNote(t, up, "", "template_refs") }},
		{"json extractor values: v1 renders through float64 and takes null as text, 2.0 renders JSON and misses on null", "noted",
			v1Def("", "", `"extract":[{"variable_name":"v","selector":"$.id","type":"json"}]`),
			func(t *testing.T, _ map[string]any, up *definition.Upgrade) {
				requireNote(t, up, stepPath+".extract[0]", "extract_json_values")
			}},
		{"json data files: v1 cloud refuses them, 2.0 reads them", "noted",
			v1Def("", `"data_config":{"data_source":"a.json","data_format":"json","mode":"random"}`, ""),
			func(t *testing.T, _ map[string]any, up *definition.Upgrade) {
				requireNote(t, up, "scenarios[0].data_config.data_format", "data_format_json")
			}},
		{"request phases: 2.0 reports connecting, TLS, sending, waiting and receiving times", "reporting-only", v1Def("", "", ""), noExtraHTTP},
		{"iterations: 2.0 counts and times each iteration", "reporting-only", v1Def("", "", ""), noExtraHTTP},
		{"transport: 2.0 names TLS and HTTP/2 errors and counts HTTP/2 responses", "reporting-only", v1Def("", "", ""), noExtraHTTP},
		{"active virtual users: 2.0 counts one from the end of its ramp-up delay, and no request cut by the run's end", "reporting-only", v1Def("", "", ""), noExtraHTTP},
		{"unbuildable requests: 2.0 leaves them untimed", "reporting-only", v1Def("", "", ""), noExtraHTTP},
		{"response time: v1 ends at the response headers, 2.0 when the body has been read", "reporting-only", v1Def("", "", ""), noExtraHTTP},
		{"description: v1 cloud drops it, 2.0 reports it", "reporting-only", v1Def(`"description":"d"`, "", ""),
			func(t *testing.T, m map[string]any, _ *definition.Upgrade) {
				eq(t, "description", m["description"], "d")
			}},
	}
	for _, r := range rows {
		t.Run(r.difference, func(t *testing.T) {
			if r.handling != "written" && r.handling != "noted" && r.handling != "reporting-only" {
				t.Fatalf("handling %q", r.handling)
			}
			up := upgrade(t, r.in)
			if len(up.Problems) > 0 {
				t.Fatalf("problems %v", up.Problems)
			}
			r.check(t, out(t, up), up)
		})
	}
}

// upgradeGolden is the recorded notes and problems of a corpus upgrade.
type upgradeGolden struct {
	Notes    []definition.UpgradeNote `json:"notes"`
	Problems []goldenProblem          `json:"problems"`
}

type goldenProblem struct {
	Path    string `json:"path"`
	Message string `json:"message"`
}

// TestUpgradeV1Corpus upgrades every v1 fixture and compares the text, the
// notes and the problems with testdata/upgrade. Without problems, Parse
// and the published schema accept the text.
func TestUpgradeV1Corpus(t *testing.T) {
	schema := compileSchema(t)
	seen := map[string]bool{}
	for _, f := range fixtures(t, "v1") {
		rel, err := filepath.Rel(filepath.Join("..", "testdata", "v1"), f)
		if err != nil {
			t.Fatal(err)
		}
		base := filepath.Join("..", "testdata", "upgrade", strings.TrimSuffix(rel, ".json"))
		seen[filepath.ToSlash(base+".json")], seen[filepath.ToSlash(base+".notes.json")] = true, true
		t.Run(filepath.ToSlash(rel), func(t *testing.T) {
			up, err := definition.UpgradeV1(readFile(t, f), definition.UpgradeOptions{})
			if err != nil {
				t.Fatalf("UpgradeV1: %v", err)
			}
			g := upgradeGolden{Notes: up.Notes, Problems: []goldenProblem{}}
			for _, p := range up.Problems {
				g.Problems = append(g.Problems, goldenProblem{p.Path, p.Message})
			}
			notes, err := json.MarshalIndent(g, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			text := append(slices.Clone(up.Definition), '\n')
			notes = append(notes, '\n')
			if *updateUpgrade {
				writeRecorded(t, base+".json", text)
				writeRecorded(t, base+".notes.json", notes)
			} else {
				if want := readFile(t, base+".json"); !bytes.Equal(text, want) {
					t.Errorf("text changed:\n got %s\nwant %s", text, want)
				}
				if want := readFile(t, base+".notes.json"); !bytes.Equal(notes, want) {
					t.Errorf("notes changed:\n got %s\nwant %s", notes, want)
				}
			}
			if len(up.Problems) == 0 {
				requireParses(t, up)
				requireSchemaAccepts(t, schema, up.Definition)
			} else if _, err := definition.Parse(up.Definition); err == nil && !hasUpgradeOnlyProblems(up) {
				t.Errorf("problems %v but Parse accepts the text", up.Problems)
			}
		})
	}
	if *updateUpgrade {
		return
	}
	for _, f := range fixtures(t, "upgrade") {
		if !seen[filepath.ToSlash(f)] {
			t.Errorf("%s has no v1 fixture", f)
		}
	}
}

// hasUpgradeOnlyProblems reports whether the upgrade has problems Parse
// cannot see: ones at a v1 validate path or a selector problem.
func hasUpgradeOnlyProblems(up *definition.Upgrade) bool {
	for _, p := range up.Problems {
		if strings.Contains(p.Path, ".validate[") || strings.HasSuffix(p.Path, ".selector") {
			return true
		}
	}
	return false
}

// TestUpgradeV1READMEExample checks the README section's examples: the
// first JSON block upgrades, with no problem, to the second (compared as
// JSON values) and the notes in the third, and the code table lists every
// note code.
func TestUpgradeV1READMEExample(t *testing.T) {
	readme := string(readFile(t, "../README.md"))
	_, section, ok := strings.Cut(readme, "\n## Upgrading a v1 definition\n")
	if !ok {
		t.Fatal(`README has no "## Upgrading a v1 definition" section`)
	}
	if i := strings.Index(section, "\n## "); i >= 0 {
		section = section[:i]
	}
	var blocks []string
	for {
		_, rest, ok := strings.Cut(section, "```json\n")
		if !ok {
			break
		}
		block, after, _ := strings.Cut(rest, "```")
		blocks = append(blocks, block)
		section = after
	}
	if len(blocks) != 3 {
		t.Fatalf("%d json blocks, want 3 (v1, 2.0, notes)", len(blocks))
	}
	up := upgrade(t, blocks[0])
	requireParses(t, up)
	if got, want := decodeAny(t, up.Definition), decodeAny(t, []byte(blocks[1])); !reflect.DeepEqual(got, want) {
		t.Errorf("README 2.0 example differs from the upgrade:\n%s", up.Definition)
	}
	// The README shows the notes without their messages.
	type shown struct {
		Path string `json:"path"`
		Kind string `json:"kind"`
		Code string `json:"code"`
	}
	var got, want []shown
	for _, n := range up.Notes {
		got = append(got, shown{n.Path, n.Kind, n.Code})
	}
	if err := json.Unmarshal([]byte(blocks[2]), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("README notes differ from the upgrade:\n got %+v\nwant %+v", got, want)
	}
	// Every note code is documented.
	for code := range definition.UpgradeNoteCodesForTest() {
		if !strings.Contains(readme, "| `"+code+"` |") {
			t.Errorf("README does not list note code %s", code)
		}
	}
}

func decodeAny(t *testing.T, b []byte) any {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	return v
}

func FuzzUpgradeV1(f *testing.F) {
	for _, file := range fixtures(f, "v1") {
		f.Add(readFile(f, file))
	}
	for _, s := range []string{
		``, `{}`, `null`, `{"schema_version":"2.0"}`,
		v1Def(`"api_key":"vt-fuzz-key-0123456789"`, "", `"request":{"method":"GET","url":"https://x/","header":{"Authorization":"Bearer fuzz-token-0123456789"},"headers":{"authorization":"Basic fuzz-other-0123456789","Host":"h"}}`),
		v1Def("", "", `"validate":[{"type":"json","selector":"$.a","expected":{"b":1}},{"type":"x"},{"type":"status_code","expected":"1"},{"type":"status_code","expected":1e20}]`),
		v1Def(`"stages":[{"duration":"1m","target":0}]`, `"data_config":{"data_source":"a","data_format":"json"}`, `"validate":[],"Validate":[{"type":"json","expected":1.5e300}]`),
	} {
		f.Add([]byte(s))
	}
	messages := definition.UpgradeMessagesForTest()
	f.Fuzz(func(t *testing.T, data []byte) {
		up, err := definition.UpgradeV1(data, definition.UpgradeOptions{})
		if err != nil {
			return
		}
		if len(up.Problems) == 0 {
			if _, err := definition.Parse(up.Definition); err != nil {
				t.Fatalf("no problems but Parse refuses the text: %v\ninput: %s\noutput: %s", err, data, up.Definition)
			}
		}
		// Messages come from a fixed set, so they hold no value from the input.
		for _, n := range up.Notes {
			if !messages[n.Message] {
				t.Fatalf("note message not from the fixed set: %+v", n)
			}
		}
		// Paths name keys, never values: no api_key or header value appears
		// in a note unless the input also uses it as a key.
		d, err := definition.Parse(data)
		if err != nil {
			t.Fatalf("UpgradeV1 accepted what Parse refuses: %v", err)
		}
		keys := jsonKeys(data)
		values := []string{d.APIKey.Reveal()}
		for _, sc := range d.Scenarios {
			for _, st := range sc.Steps {
				for _, v := range st.Request.Header {
					values = append(values, v)
				}
				for _, vs := range st.Request.Headers {
					values = append(values, vs...)
				}
			}
		}
		for _, v := range values {
			if len(v) < 8 || strings.Contains(keys, v) {
				continue
			}
			for _, n := range up.Notes {
				if strings.Contains(n.Path, v) {
					t.Fatalf("note path %q carries the value %q", n.Path, v)
				}
			}
		}
	})
}

// jsonKeys returns every object key in data, newline-joined.
func jsonKeys(data []byte) string {
	var b strings.Builder
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, c := range x {
				b.WriteString(k)
				b.WriteByte('\n')
				walk(c)
			}
		case []any:
			for _, c := range x {
				walk(c)
			}
		}
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if dec.Decode(&v) == nil {
		walk(v)
	}
	return b.String()
}

func TestUpgradeMessagesAreFixed(t *testing.T) {
	codes := definition.UpgradeNoteCodesForTest()
	if len(codes) == 0 || len(definition.UpgradeMessagesForTest()) < len(codes) {
		t.Fatal("message set smaller than the code set")
	}
}
