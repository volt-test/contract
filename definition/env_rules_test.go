package definition_test

import (
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/volt-test/contract/definition"
)

const invalidEnvNameText = "an ${env.*} reference has an invalid name; names use letters, digits and _"

// envDoc is a 2.0 definition whose test-level var v holds vars, whose
// first step has the URL https://api.test<url> and the header X-A, and
// whose second step is a step group with one step whose URL is
// https://api.test<group>. Empty arguments leave their value out. It is
// built with encoding/json so templates need no escaping.
func envDoc(t *testing.T, vars, url, header, group string) []byte {
	t.Helper()
	req := map[string]any{"method": "GET", "url": "https://api.test" + url}
	if header != "" {
		req["headers"] = map[string]any{"X-A": header}
	}
	steps := []any{map[string]any{"name": "a", "request": req}}
	if group != "" {
		steps = append(steps, map[string]any{"name": "g", "repeat": map[string]any{"until": "done", "max": 2}, "steps": []any{
			map[string]any{"name": "gi", "request": map[string]any{"method": "GET", "url": "https://api.test" + group}},
		}})
	}
	doc := map[string]any{"schema_version": "2.0", "name": "env", "virtual_users": 1,
		"scenarios": []any{map[string]any{"name": "s", "steps": steps}}}
	if vars != "" {
		doc["vars"] = map[string]any{"v": vars}
	}
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Parse refuses, in v2, an ${env.*} reference whose name is not letters,
// digits and _, at the path of the template, once per path, with a fixed
// message that never repeats the name: a shell-style ${env.TOKEN:-x}
// carries its default, which can be a secret, in the name.
func TestParseRefusesInvalidEnvNames(t *testing.T) {
	const rp = "scenarios[0].steps[0].request"
	for _, ref := range []string{"${env.TOKEN:-x}", "${env.A B}", "${env.A-B|default:\"x\"}", "${env.}"} {
		for _, pos := range []struct {
			where, path string
			doc         func(v string) map[string]any
		}{
			{"header", rp + ".headers.Authorization", func(v string) map[string]any {
				return envStepDoc(map[string]any{"headers": map[string]any{"Authorization": "Bearer " + v}}, nil, nil)
			}},
			{"url", rp + ".url", func(v string) map[string]any {
				return envStepDoc(map[string]any{"url": "https://api.test/" + v}, nil, nil)
			}},
			{"body", rp + ".body", func(v string) map[string]any {
				return envStepDoc(map[string]any{"method": "POST", "body": "k=" + v,
					"headers": map[string]any{"Content-Type": "text/plain"}}, nil, nil)
			}},
			{"body_json", rp + ".body_json.k", func(v string) map[string]any {
				return envStepDoc(map[string]any{"method": "POST", "body_type": "json", "body_json": map[string]any{"k": v}}, nil, nil)
			}},
			{"var", "vars.v", func(v string) map[string]any {
				return envStepDoc(nil, map[string]any{"vars": map[string]any{"v": v}}, nil)
			}},
			{"test cookie", "cookies.c", func(v string) map[string]any {
				return envStepDoc(nil, map[string]any{"cookies": map[string]any{"c": v}}, nil)
			}},
			{"scenario cookie", "scenarios[0].cookies.c", func(v string) map[string]any {
				return envStepDoc(nil, nil, map[string]any{"cookies": map[string]any{"c": v}})
			}},
			{"step cookie", "scenarios[0].steps[0].cookies.c", func(v string) map[string]any {
				return envStepDoc(map[string]any{"cookies": map[string]any{"c": v}}, nil, nil)
			}},
		} {
			t.Run(pos.where+" "+ref, func(t *testing.T) {
				data := marshalDoc(t, pos.doc(ref))
				got := problemStrings(t, data)
				want := []string{pos.path + ": " + invalidEnvNameText}
				if !reflect.DeepEqual(got, want) {
					t.Errorf("problems:\n got %q\nwant %q", got, want)
				}
				_, err := definition.Parse(data)
				for _, leak := range []string{"TOKEN", ":-x", "A B", "A-B", `"x"`} {
					if err != nil && strings.Contains(err.Error(), leak) {
						t.Errorf("error repeats the reference (%q): %v", leak, err)
					}
				}
			})
		}
	}
}

// envStepDoc is a 2.0 definition with one scenario and one step; step
// keys go on the step's request except cookies, which go on the step,
// top keys on the definition and scenario keys on the scenario.
func envStepDoc(step, top, scenario map[string]any) map[string]any {
	req := map[string]any{"method": "GET", "url": "https://api.test/"}
	st := map[string]any{"name": "a", "request": req}
	for k, v := range step {
		if k == "cookies" {
			st[k] = v
			continue
		}
		req[k] = v
	}
	sc := map[string]any{"name": "s", "steps": []any{st}}
	for k, v := range scenario {
		sc[k] = v
	}
	doc := map[string]any{"schema_version": "2.0", "name": "env", "virtual_users": 1, "scenarios": []any{sc}}
	for k, v := range top {
		doc[k] = v
	}
	return doc
}

func marshalDoc(t *testing.T, doc map[string]any) []byte {
	t.Helper()
	b, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Several invalid references in one value give one problem at its path;
// another value gets its own. An expression body is not read for env
// names, and neither is literal text in a check or condition.
func TestParseInvalidEnvNamesOncePerPath(t *testing.T) {
	data := marshalDoc(t, envStepDoc(map[string]any{"method": "POST",
		"body":    "${env.A B}${env.A B}${env.-}${env.OK}",
		"headers": map[string]any{"Content-Type": "text/plain", "X-A": "${env.a.b}", "X-E": `${expr: "${env.A B}"}`},
	}, nil, nil))
	want := []string{
		"scenarios[0].steps[0].request.body: " + invalidEnvNameText,
		"scenarios[0].steps[0].request.headers.X-A: " + invalidEnvNameText,
	}
	if got := problemStrings(t, data); !reflect.DeepEqual(got, want) {
		t.Errorf("problems:\n got %q\nwant %q", got, want)
	}
	literal := marshalDoc(t, envStepDoc(nil, nil, nil))
	var doc map[string]any
	if err := json.Unmarshal(literal, &doc); err != nil {
		t.Fatal(err)
	}
	st := doc["scenarios"].([]any)[0].(map[string]any)["steps"].([]any)[0].(map[string]any)
	st["checks"] = []any{map[string]any{"type": "body", "contains": "${env.A B}"}}
	mustParse(t, marshalDoc(t, doc))
}

// A valid name with filters, a default among them, parses; so does a
// default holding a space, a quoted "|" or nothing.
func TestParseAcceptsEnvDefaults(t *testing.T) {
	for _, v := range []string{
		`${env.A|default:"x"}`, `${env.A|upper|default:"x"}`, `${env.A|default:"x y"}`,
		`${env.A|default:"a|b"}`, `${env.A|default:""}`, `${env.A_1|default:"x"}-${env.A_1}`,
	} {
		mustParse(t, marshalDoc(t, envStepDoc(map[string]any{"headers": map[string]any{"X-A": v}}, nil, nil)))
	}
}

// v1 definitions are not scanned for ${env.*} names: the v1 engines read
// them as they always have.
func TestV1KeepsInvalidEnvNames(t *testing.T) {
	data := []byte(`{"name": "v1", "virtual_users": 1, "scenarios": [{"name": "s", "steps": [{"name": "a",
		"request": {"method": "GET", "url": "https://api.test/${env.A B}", "header": {"X": "${env.TOKEN:-x}"}}}]}]}`)
	d := mustParse(t, data)
	if !d.IsV1() {
		t.Fatal("not read as v1")
	}
}

// A reference with a valid default needs no value, so MissingEnvProblems
// skips it; a reference without one is still reported, even after a
// defaulted one of the same name in the same value or an earlier field.
func TestMissingEnvProblemsDefaults(t *testing.T) {
	const url, hdr, grp = "scenarios[0].steps[0].request.url", "scenarios[0].steps[0].request.headers.X-A",
		"scenarios[0].steps[1].steps[0].request.url"
	for _, tc := range []struct {
		name                     string
		vars, url, header, group string
		want                     []definition.Problem
	}{
		{"defaulted name with no value", "", `/${env.A|default:"x"}`, "", "", nil},
		{"empty default", "", `/${env.A|default:""}`, "", "", nil},
		{"same value, default first", "", "/", `${env.A|default:"x"}-${env.A}`, "",
			[]definition.Problem{missingEnv(hdr, "${env.A}")}},
		{"same value, default last", "", "/", `${env.A}-${env.A|default:"x"}`, "",
			[]definition.Problem{missingEnv(hdr, "${env.A}")}},
		{"var before step", `${env.A|default:"x"}`, "/${env.A}", "", "",
			[]definition.Problem{missingEnv(url, "${env.A}")}},
		{"step before group", "", `/${env.A|default:"x"}`, "", "/${env.A}",
			[]definition.Problem{missingEnv(grp, "${env.A}")}},
		{"unquoted default", "", "/${env.A|default:x}", "", "", []definition.Problem{missingEnv(url, "${env.A}")}},
		{"unterminated default", "", `/${env.A|default:"x}`, "", "", []definition.Problem{missingEnv(url, "${env.A}")}},
		{"quote inside default", "", `/${env.A|default:"a"b"}`, "", "", []definition.Problem{missingEnv(url, "${env.A}")}},
		{"another filter", "", "/${env.A|upper}", "", "", []definition.Problem{missingEnv(url, "${env.A}")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantMissingEnv(t, envDoc(t, tc.vars, tc.url, tc.header, tc.group), nil, tc.want)
		})
	}
}

// envNamesCases is the rule for which ${env.*} names a definition reads
// and which of them need a value, as plain data: vars is the value of a
// test-level var, url and header the URL path and X-A header of a step,
// group the URL path of a step inside a later step group (see envDoc), and
// want the names in first-appearance order (vars, url, header, group). A
// name is optional only when every reference to it has a default, a
// filter written exactly default:"<text without a double quote>" anywhere
// in its chain, the chain split on "|" outside double quotes. Keep the
// rows plain so another reader can copy them.
var envNamesCases = []struct {
	name                     string
	vars, url, header, group string
	want                     []definition.EnvName
}{
	{"no reference", "", "/", "", "", nil},
	{"required only", "", "/${env.A}", "", "", []definition.EnvName{{Name: "A"}}},
	{"optional only", "", `/${env.A|default:"x"}`, "", "", []definition.EnvName{{Name: "A", Optional: true}}},
	{"empty default", "", `/${env.A|default:""}`, "", "", []definition.EnvName{{Name: "A", Optional: true}}},
	{"repeated default", "", `/${env.A|default:"x"}`, `${env.A|default:"y"}`, "",
		[]definition.EnvName{{Name: "A", Optional: true}}},
	{"var default, step required", `${env.A|default:"x"}`, "/${env.A}", "", "", []definition.EnvName{{Name: "A"}}},
	{"step required, header default", "", "/${env.A}", `${env.A|default:"x"}`, "", []definition.EnvName{{Name: "A"}}},
	{"same value, default first", "", "/", `${env.A|default:"x"}-${env.A}`, "", []definition.EnvName{{Name: "A"}}},
	{"unquoted default", "", "/${env.A|default:x}", "", "", []definition.EnvName{{Name: "A"}}},
	{"no closing brace is literal", "", `/${env.A|default:"x`, "", "", nil},
	{"unterminated default value", "", `/${env.A|default:"x}`, "", "", []definition.EnvName{{Name: "A"}}},
	{"default cut by a brace", "", "/", `${env.A|default:"a}b"}`, "", []definition.EnvName{{Name: "A"}}},
	{"default cut to its opening quote", "", "/", `${env.A|default:"}"}`, "", []definition.EnvName{{Name: "A"}}},
	{"quote inside default", "", `/${env.A|default:"a"b"}`, "", "", []definition.EnvName{{Name: "A"}}},
	{"text after default", "", `/${env.A|default:"x"y}`, "", "", []definition.EnvName{{Name: "A"}}},
	{"space before value", "", `/${env.A|default: "x"}`, "", "", []definition.EnvName{{Name: "A"}}},
	{"another filter name", "", `/${env.A|defaults:"x"}`, "", "", []definition.EnvName{{Name: "A"}}},
	{"no default", "", "/${env.A|upper}", "", "", []definition.EnvName{{Name: "A"}}},
	{"filter before default", "", `/${env.A|upper|default:"x"}`, "", "", []definition.EnvName{{Name: "A", Optional: true}}},
	{"filter after default", "", `/${env.A|default:"x"|upper}`, "", "", []definition.EnvName{{Name: "A", Optional: true}}},
	{"filters around default", "", `/${env.A|trim|default:"x"|lower}`, "", "", []definition.EnvName{{Name: "A", Optional: true}}},
	{"quoted pipe in default", "", "/", `${env.A|default:"a|b"}`, "", []definition.EnvName{{Name: "A", Optional: true}}},
	{"quoted pipe, then a filter", "", "/", `${env.A|default:"a|b"|upper}`, "", []definition.EnvName{{Name: "A", Optional: true}}},
	{"quoted pipe, unbalanced", "", "/", `${env.A|default:"a|upper}`, "", []definition.EnvName{{Name: "A"}}},
	{"group step required", "", "/", "", "/${env.G}", []definition.EnvName{{Name: "G"}}},
	{"group step optional", "", "/", "", `/${env.G|default:"x"}`, []definition.EnvName{{Name: "G", Optional: true}}},
	{"group step makes a name required", "", `/${env.G|default:"x"}`, "", "/${env.G}", []definition.EnvName{{Name: "G"}}},
	{"expression not read", "", `/${expr: "${env.A}"}${env.B}`, "", "", []definition.EnvName{{Name: "B"}}},
	{"first appearance order", "${env.B}", `/${env.A}/${env.B|default:"x"}`, `${env.C|default:"y"}`, "/${env.A}/${env.D}",
		[]definition.EnvName{{Name: "B"}, {Name: "A"}, {Name: "C", Optional: true}, {Name: "D"}}},
}

// EnvNames lists every distinct name in first-appearance order, optional
// only when every reference has a default, and agrees with
// MissingEnvProblems: the names it reports with no values are exactly the
// required ones, and supplying those reports nothing.
func TestEnvNames(t *testing.T) {
	for _, tc := range envNamesCases {
		t.Run(tc.name, func(t *testing.T) {
			d := mustParse(t, envDoc(t, tc.vars, tc.url, tc.header, tc.group))
			got := definition.EnvNames(d)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("EnvNames = %+v, want %+v", got, tc.want)
			}
			var required []string
			have := map[string]bool{}
			for _, n := range got {
				if !n.Optional {
					required = append(required, n.Name)
					have[n.Name] = true
				}
			}
			var reported []string
			seen := map[string]bool{}
			for _, p := range definition.MissingEnvProblems(d, nil) {
				name := strings.TrimSuffix(strings.TrimPrefix(strings.Fields(p.Message)[0], "${env."), "}")
				if !seen[name] {
					seen[name] = true
					reported = append(reported, name)
				}
			}
			if !reflect.DeepEqual(reported, required) {
				t.Errorf("MissingEnvProblems reports %q, EnvNames requires %q", reported, required)
			}
			if ps := definition.MissingEnvProblems(d, have); ps != nil {
				t.Errorf("MissingEnvProblems with every required name = %v, want nil", ps)
			}
		})
	}
}

// EnvNames returns nil for nil and v1, and leaves out a name the engine
// refuses, which only a hand-built definition can hold.
func TestEnvNamesEdges(t *testing.T) {
	if got := definition.EnvNames(nil); got != nil {
		t.Errorf("EnvNames(nil) = %v", got)
	}
	v1 := mustParse(t, []byte(`{"name": "v1", "virtual_users": 1, "scenarios": [{"name": "s", "steps": [{"name": "a",
		"request": {"method": "GET", "url": "https://api.test/${env.A}"}}]}]}`))
	if got := definition.EnvNames(v1); got != nil {
		t.Errorf("EnvNames(v1) = %v", got)
	}
	v2 := definition.SchemaVersion{Major: 2}
	d := &definition.Definition{SchemaVersion: &v2, Scenarios: []definition.Scenario{{Steps: []definition.Step{
		{Request: definition.Request{URL: `${env.A B}${env.OK|default:"x"}${env.TOKEN:-x}`}},
	}}}}
	if got, want := definition.EnvNames(d), []definition.EnvName{{Name: "OK", Optional: true}}; !reflect.DeepEqual(got, want) {
		t.Errorf("EnvNames = %+v, want %+v", got, want)
	}
}

// A hand-built definition skips Parse, so MissingEnvProblems still reports
// an invalid name, with or without a default, without its text.
func TestMissingEnvProblemsInvalidNameBuilt(t *testing.T) {
	v2 := definition.SchemaVersion{Major: 2}
	d := &definition.Definition{SchemaVersion: &v2, Scenarios: []definition.Scenario{{Steps: []definition.Step{
		{Request: definition.Request{
			URL:  `${env.SENTINEL-a|default:"SENTINEL-d"}`,
			Body: "${env.SENTINEL-a}${env.SENTINEL-a}${env.SENTINEL b}${env.OK}",
			Headers: map[string]definition.HeaderValues{
				"Authorization": {"Bearer ${env.TOKEN:-SENTINEL-x}"},
				"Z":             {"${env.}"},
			},
		}},
	}}}}
	const rp = "scenarios[0].steps[0].request"
	want := []definition.Problem{
		invalidEnv(rp + ".url"),
		invalidEnv(rp + ".body"),
		invalidEnv(rp + ".body"),
		missingEnv(rp+".body", "${env.OK}"),
		invalidEnv(rp + ".headers.Authorization"),
		invalidEnv(rp + ".headers.Z"),
	}
	got := definition.MissingEnvProblems(d, nil)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("MissingEnvProblems =\n%s\nwant\n%s", cloudProblemLines(got), cloudProblemLines(want))
	}
	for _, p := range got {
		if strings.Contains(p.String(), "SENTINEL") {
			t.Errorf("problem repeats an invalid name or a default: %s", p)
		}
	}
	// A supplied valid name drops out; the invalid ones stay.
	got = definition.MissingEnvProblems(d, map[string]bool{"OK": true})
	if want := append(want[:3:3], want[4:]...); !reflect.DeepEqual(got, want) {
		t.Errorf("MissingEnvProblems with OK =\n%s\nwant\n%s", cloudProblemLines(got), cloudProblemLines(want))
	}
}

// The invalid-name fixture fails Parse with one problem per position, and
// the defaults fixture parses and lists its names.
func TestEnvFixtures(t *testing.T) {
	_, err := definition.Parse(readFile(t, "../testdata/v2/invalid/structure_env_name_invalid.json"))
	var ve *definition.ValidationError
	if !errors.As(err, &ve) {
		t.Fatalf("Parse error = %v, want *ValidationError", err)
	}
	const rp = "scenarios[0].steps[0]"
	want := []string{
		"vars.v: " + invalidEnvNameText,
		"scenarios[0].cookies.c: " + invalidEnvNameText,
		rp + ".request.url: " + invalidEnvNameText,
		rp + ".request.body: " + invalidEnvNameText,
		rp + ".request.headers.Authorization: " + invalidEnvNameText,
		rp + ".cookies.s: " + invalidEnvNameText,
	}
	var got []string
	for _, p := range ve.Problems {
		got = append(got, p.String())
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("problems:\n got %q\nwant %q", got, want)
	}
	if strings.Contains(err.Error(), "TOKEN") || strings.Contains(err.Error(), "A B") {
		t.Errorf("error repeats a name: %v", err)
	}

	d := mustParse(t, readFile(t, "../testdata/v2/valid/env_defaults.json"))
	wantNames := []definition.EnvName{
		{Name: "REGION", Optional: true},
		{Name: "API_TOKEN"},
		{Name: "TENANT", Optional: true},
		{Name: "TRACE"},
	}
	if got := definition.EnvNames(d); !reflect.DeepEqual(got, wantNames) {
		t.Errorf("EnvNames = %+v, want %+v", got, wantNames)
	}
	wantMissing := []definition.Problem{
		missingEnv("scenarios[0].steps[0].request.headers.Authorization", "${env.API_TOKEN}"),
		missingEnv("scenarios[0].steps[1].steps[0].request.headers.X-Trace", "${env.TRACE}"),
	}
	wantMissingEnv(t, readFile(t, "../testdata/v2/valid/env_defaults.json"), nil, wantMissing)
}
