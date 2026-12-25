package definition_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/invopop/jsonschema"
	validator "github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/volt-test/contract/definition"
)

var update = flag.Bool("update", false, "regenerate the generated files under schema/ and testdata/")

const (
	schemaPath = "../schema/test-definition.schema.json"
	schemaID   = "https://raw.githubusercontent.com/volt-test/contract/main/schema/test-definition.schema.json"
)

// generateSchema builds the published JSON Schema for v2 definitions from
// the Go types. Fields tagged jsonschema:"-" (v1-only and dispatch-only)
// are left out; every object rejects unknown keys.
func generateSchema(t *testing.T) []byte {
	t.Helper()
	var v2 []any
	for _, s := range definition.SupportedSchemaVersions() {
		if v, err := definition.ParseSchemaVersion(s); err == nil && v.Major >= 2 {
			v2 = append(v2, s)
		}
	}
	thresholdType := reflect.TypeOf(definition.ThresholdConfig{})
	r := &jsonschema.Reflector{
		RequiredFromJSONSchemaTags: true,
		ExpandedStruct:             true,
		Mapper: func(t reflect.Type) *jsonschema.Schema {
			switch t {
			case reflect.TypeOf(definition.SchemaVersion{}):
				return &jsonschema.Schema{Type: "string", Enum: v2}
			case thresholdType:
				return &jsonschema.Schema{Ref: "#/$defs/Threshold"}
			case reflect.TypeOf(definition.Scalar{}):
				return &jsonschema.Schema{AnyOf: []*jsonschema.Schema{
					{Type: "string"}, {Type: "number"}, {Type: "boolean"},
				}}
			case reflect.TypeOf(definition.JSONBody(nil)):
				return &jsonschema.Schema{AnyOf: []*jsonschema.Schema{{Type: "object"}, {Type: "array"}}}
			case reflect.TypeOf(definition.Fields(nil)):
				return &jsonschema.Schema{Type: "object", AdditionalProperties: &jsonschema.Schema{Type: "string"}}
			case reflect.TypeOf(definition.HeaderValues(nil)):
				one := uint64(1)
				return &jsonschema.Schema{AnyOf: []*jsonschema.Schema{
					{Type: "string"},
					{Type: "array", Items: &jsonschema.Schema{Type: "string"}, MinItems: &one},
				}}
			}
			return nil
		},
	}
	// Field descriptions come from the field comments in types.go.
	if err := r.AddGoComments("github.com/volt-test/contract/definition", "./"); err != nil {
		t.Fatal(err)
	}
	s := r.Reflect(&definition.Definition{})
	s.Definitions["Threshold"] = thresholdSchema(t, thresholdType)
	s.ID = schemaID
	s.Title = "VoltTest test definition"

	// Type descriptions are written here rather than taken from the Go
	// doc comments, which follow Go conventions ("Definition is ...").
	s.Description = "A VoltTest load test: the load profile, the system under test and the scenarios that virtual users run."
	stepGroups(t, s)
	typeDescriptions := map[string]string{
		"Stage":        "One stage of a staged load profile.",
		"RegionWeight": "One VoltTest Cloud region and its percent of the virtual users.",
		"Target":       "The system under test.",
		"Scenario":     "A sequence of steps that a virtual user runs.",
		"DataConfig":   "A CSV or JSON data source. Each virtual user takes rows according to mode.",
		"Step":         "One HTTP request in a scenario.",
		"StepGroup":    "Steps that run in order as one unit under repeat. A group has no request of its own, and its steps cannot be groups.",
		"Repeat":       "Runs a step or a step group again until an expression is true, at most max times.",
		"Foreach":      "Runs a step once per element of a list variable.",
		"Request":      "An HTTP request. The URL, body, header values, the string values of body_json, the values of fields and file names may contain ${variable} references; keys, field names and file contents are sent as written.",
		"FilePart":     "One file of a multipart request body: a path or base64 content, with an optional file name and media type.",
		"Extract":      "A value to capture from the response.",
		"Check":        "An assertion on the response: a type, a selector where the type needs one, and exactly one operator.",
		"Threshold":    "A pass/fail rule: an expression such as \"p95 < 500ms\", or an object with the expression and abort settings.",
		"HTTPOptions":  "HTTP client options for every request: redirects, the HTTP version, response bodies and connection timeouts.",
		"TLSOptions":   "TLS options for HTTPS targets: verification, minimum version and client certificates.",
		"Load":         "A load profile: an arrival rate (rate, ramping_rate), where iterations start at a set rate and are picked up by idle virtual users, or, on a scenario only, the scenario's own virtual users (constant, stages).",
		"RateStage":    "One stage of a ramping_rate or stages load profile. The value moves linearly to each stage's target over that stage's duration; the rate starts at 0 and the number of virtual users at initial_virtual_users.",
	}
	for name, def := range s.Definitions {
		desc, ok := typeDescriptions[name]
		if !ok {
			t.Fatalf("no description for $defs.%s", name)
		}
		def.Description = desc
	}

	// Rules Parse applies that the reflector cannot derive from the types.
	// They may only make the schema stricter where Parse is stricter still:
	// the schema must never reject a definition Parse accepts.
	// Load model: non-empty stages, at least one virtual user, or load
	// alone. The other keys may be written with their zero value.
	loadModels(s)
	s.Definitions["DataConfig"].AnyOf = []*jsonschema.Schema{
		{Required: []string{"data_source"}},
		{Required: []string{"data_content"}},
	}
	checkSchemaRules(t, s)
	checkTypeRules(t, s)
	setupTeardownRules(t, s)
	oncePerVURules(t, s)
	ownLoadRules(t, s)
	bodyRules(t, s)
	responseRules(t, s)
	cookieVarRules(t, s)

	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return append(b, '\n')
}

// loadModels adds the load model rules: the top-level choice between
// stages, virtual_users and load, or none of them when every load
// scenario has its own load (and then only then); initial_virtual_users
// and ramp_down_grace with stages only, and stop_grace with any model; the
// keys each load type requires or forbids; only the arrival-rate types at
// the top level, without their own stop_grace; a ramping_rate load with a
// stage target above 0; and a stages load with a stage target or
// initial_virtual_users above 0. Zero values read as absent, so a
// forbidden key may still be written with its zero value, except
// initial_virtual_users, where 0 is a value.
func loadModels(s *jsonschema.Schema) {
	zero, one := uint64(0), uint64(1)
	// obj returns a schema with the properties kv (name, schema, ...),
	// requiring the names in required.
	obj := func(required []string, kv ...any) *jsonschema.Schema {
		p := jsonschema.NewProperties()
		for i := 0; i < len(kv); i += 2 {
			p.Set(kv[i].(string), kv[i+1].(*jsonschema.Schema))
		}
		return &jsonschema.Schema{Required: required, Properties: p}
	}
	none := func() *jsonschema.Schema { return &jsonschema.Schema{Maximum: json.Number("0")} }
	empty := func() *jsonschema.Schema { return &jsonschema.Schema{MaxLength: &zero} }
	noItems := func() *jsonschema.Schema { return &jsonschema.Schema{MaxItems: &zero} }
	atLeastOne := func() *jsonschema.Schema { return &jsonschema.Schema{Minimum: json.Number("1")} }
	nonEmpty := func() *jsonschema.Schema { return &jsonschema.Schema{MinLength: &one} }

	// A scenario that does not use the test-level model: one with its own
	// load, or a run_once or teardown scenario.
	flagged := func(k string) *jsonschema.Schema { return obj([]string{k}, k, &jsonschema.Schema{Const: true}) }
	notTopLevel := func() *jsonschema.Schema {
		return &jsonschema.Schema{AnyOf: []*jsonschema.Schema{
			{Required: []string{"load"}}, flagged("run_once"), flagged("teardown"),
		}}
	}
	usesTop := func() *jsonschema.Schema { return &jsonschema.Schema{Contains: &jsonschema.Schema{Not: notTopLevel()}} }
	noLoad := func() *jsonschema.Schema { return &jsonschema.Schema{Required: []string{"load"}} }
	staged := obj([]string{"stages"}, "stages", &jsonschema.Schema{MinItems: &one}, "scenarios", usesTop())
	staged.Not = noLoad()
	// initial_virtual_users and ramp_down_grace need stages.
	noRamp := jsonschema.FalseSchema
	constant := obj([]string{"virtual_users"}, "virtual_users", atLeastOne(), "scenarios", usesTop(),
		"initial_virtual_users", noRamp, "ramp_down_grace", empty())
	constant.Not = noLoad()
	ownOnly := obj(nil, "virtual_users", none(), "duration", empty(), "ramp_up", empty(), "stages", noItems(),
		"initial_virtual_users", noRamp, "ramp_down_grace", empty(), "stop_grace", empty(),
		"scenarios", &jsonschema.Schema{Items: notTopLevel()})
	ownOnly.Not = noLoad()
	s.AnyOf = []*jsonschema.Schema{
		staged,
		constant,
		obj([]string{"load"}, "virtual_users", none(), "duration", empty(), "ramp_up", empty(), "stages", noItems(),
			"initial_virtual_users", noRamp, "ramp_down_grace", empty(), "scenarios", usesTop()),
		ownOnly,
	}
	top, _ := s.Properties.Get("load")
	top.Properties = obj(nil, "type", &jsonschema.Schema{Enum: []any{string(definition.LoadRate), string(definition.LoadRampingRate)}},
		"stop_grace", empty()).Properties

	running := func() *jsonschema.Schema {
		return &jsonschema.Schema{MinItems: &one, Contains: obj([]string{"target"}, "target", atLeastOne())}
	}
	is := func(t definition.LoadType) *jsonschema.Schema { return &jsonschema.Schema{Const: string(t)} }
	// A stages pool runs when a stage target or initial_virtual_users is
	// above 0.
	pool := obj([]string{"stages"},
		"type", is(definition.LoadStages), "stages", &jsonschema.Schema{MinItems: &one}, "rate", none(), "time_unit", empty(),
		"duration", empty(), "virtual_users", none(), "preallocated_virtual_users", none(), "max_virtual_users", none())
	pool.AnyOf = []*jsonschema.Schema{
		obj(nil, "stages", &jsonschema.Schema{Contains: obj([]string{"target"}, "target", atLeastOne())}),
		obj([]string{"initial_virtual_users"}, "initial_virtual_users", atLeastOne()),
	}
	s.Definitions["Load"].AnyOf = []*jsonschema.Schema{
		obj([]string{"rate", "duration", "preallocated_virtual_users"},
			"type", is(definition.LoadRate), "rate", atLeastOne(), "duration", nonEmpty(), "stages", noItems(),
			"virtual_users", none(), "preallocated_virtual_users", atLeastOne(),
			"initial_virtual_users", noRamp, "ramp_down_grace", empty()),
		obj([]string{"stages", "preallocated_virtual_users"},
			"type", is(definition.LoadRampingRate), "rate", none(), "duration", empty(), "stages", running(),
			"virtual_users", none(), "preallocated_virtual_users", atLeastOne(),
			"initial_virtual_users", noRamp, "ramp_down_grace", empty()),
		obj([]string{"virtual_users", "duration"},
			"type", is(definition.LoadConstant), "virtual_users", atLeastOne(), "duration", nonEmpty(),
			"rate", none(), "time_unit", empty(), "stages", noItems(), "preallocated_virtual_users", none(), "max_virtual_users", none(),
			"initial_virtual_users", noRamp, "ramp_down_grace", empty()),
		pool,
	}
}

// stepGroups splits the reflected step into a leaf step ($defs.Step,
// without steps) and a step group ($defs.StepGroup: name, repeat and
// steps, whose steps are leaf steps without repeat, foreach or
// once_per_vu), picked by the steps key, and adds the rules on skip_if, only_if, repeat and
// foreach that a JSON Schema can state. Unique names across groups,
// expressions and templates are Parse's alone.
func stepGroups(t *testing.T, s *jsonschema.Schema) {
	t.Helper()
	step := s.Definitions["Step"]
	prop := func(def *jsonschema.Schema, name string) *jsonschema.Schema {
		p, ok := def.Properties.Get(name)
		if !ok {
			t.Fatalf("schema has no property %s", name)
		}
		return p
	}
	name, repeat, steps := prop(step, "name"), prop(step, "repeat"), prop(step, "steps")
	step.Properties.Delete("steps")

	one := uint64(1)
	inGroup := jsonschema.NewProperties()
	inGroup.Set("repeat", jsonschema.FalseSchema)
	inGroup.Set("foreach", jsonschema.FalseSchema)
	inGroup.Set("once_per_vu", &jsonschema.Schema{Const: false})
	steps.MinItems = &one
	steps.Items = &jsonschema.Schema{AllOf: []*jsonschema.Schema{
		{Ref: "#/$defs/Step"}, {Properties: inGroup},
	}}
	group := jsonschema.NewProperties()
	group.Set("name", name)
	group.Set("repeat", repeat)
	group.Set("steps", steps)
	s.Definitions["StepGroup"] = &jsonschema.Schema{
		Type: "object", Properties: group, Required: []string{"name", "repeat", "steps"},
		AdditionalProperties: jsonschema.FalseSchema,
	}
	// A step with steps is a group; deciding on that key gives an editor
	// one schema to report against.
	prop(s.Definitions["Scenario"], "steps").Items = &jsonschema.Schema{
		If:   &jsonschema.Schema{Required: []string{"steps"}},
		Then: &jsonschema.Schema{Ref: "#/$defs/StepGroup"},
		Else: &jsonschema.Schema{Ref: "#/$defs/Step"},
	}

	// skip_if and only_if not both, "" reading as absent; foreach not
	// with repeat.
	zero := uint64(0)
	emptyKey := func(k string) *jsonschema.Schema {
		p := jsonschema.NewProperties()
		p.Set(k, &jsonschema.Schema{MaxLength: &zero})
		return &jsonschema.Schema{Properties: p}
	}
	step.DependentSchemas = map[string]*jsonschema.Schema{
		"skip_if": {AnyOf: []*jsonschema.Schema{emptyKey("skip_if"), emptyKey("only_if")}},
		"foreach": {Not: &jsonschema.Schema{Required: []string{"repeat"}}},
	}
	reserved := func(vs ...string) *jsonschema.Schema {
		enum := make([]any, len(vs))
		for i, v := range vs {
			enum[i] = v
		}
		return &jsonschema.Schema{Enum: enum}
	}
	foreach := s.Definitions["Foreach"]
	prop(foreach, "var").Not = reserved("env", "fake")
	prop(foreach, "in").Not = reserved("${env}", "${fake}")
}

// ownLoadRules adds the rules for a scenario's own load: no weight, not on
// a run_once or teardown scenario, and start_at only with a load. It
// extends the dependentSchemas that setupTeardownRules sets.
func ownLoadRules(t *testing.T, s *jsonschema.Schema) {
	t.Helper()
	scenario := s.Definitions["Scenario"]
	for _, k := range []string{"load", "start_at"} {
		if _, ok := scenario.Properties.Get(k); !ok {
			t.Fatalf("schema has no property Scenario.%s", k)
		}
	}
	p := jsonschema.NewProperties()
	p.Set("weight", &jsonschema.Schema{Maximum: json.Number("0")})
	p.Set("run_once", &jsonschema.Schema{Const: false})
	p.Set("teardown", &jsonschema.Schema{Const: false})
	scenario.DependentSchemas["load"] = &jsonschema.Schema{Properties: p}
	// start_at "" reads as absent.
	zero := uint64(0)
	noStart := jsonschema.NewProperties()
	noStart.Set("start_at", &jsonschema.Schema{MaxLength: &zero})
	scenario.DependentSchemas["start_at"] = &jsonschema.Schema{AnyOf: []*jsonschema.Schema{
		{Properties: noStart}, {Required: []string{"load"}},
	}}
}

// cookieVarRules adds the name and value rules of cookies and vars at
// every level, clear_cookies only where auto_handle_cookies is not false,
// and has_header only with data_format "csv". A cookie value is
// cookie-octets outside ${...} references (from ${ to the first }), with
// no CR, LF or NUL anywhere, which is what Parse checks.
func cookieVarRules(t *testing.T, s *jsonschema.Schema) {
	t.Helper()
	prop := func(def *jsonschema.Schema, name string) *jsonschema.Schema {
		p, ok := def.Properties.Get(name)
		if !ok {
			t.Fatalf("schema has no property %s", name)
		}
		return p
	}
	for _, def := range []*jsonschema.Schema{s, s.Definitions["Scenario"], s.Definitions["Step"]} {
		c := prop(def, "cookies")
		c.PropertyNames = &jsonschema.Schema{Pattern: "^[!#$%&'*+.^_`|~0-9A-Za-z-]+$"}
		// A value with a ${expr: ...} passes whole: an expression's end
		// depends on its quotes and braces, which Parse alone follows.
		c.AdditionalProperties.Pattern = `^(?:[\x21\x23-\x2B\x2D-\x3A\x3C-\x5B\x5D-\x7E]|\$\{[^}\r\n\x00]*\})*$|^[^\r\n\x00]*\$\{expr:[^\r\n\x00]*$`
	}
	for _, def := range []*jsonschema.Schema{s, s.Definitions["Scenario"]} {
		prop(def, "vars").PropertyNames = &jsonschema.Schema{Pattern: "^[A-Za-z0-9_-]+$",
			Not: &jsonschema.Schema{Enum: []any{"env", "fake"}}}
	}
	auto := jsonschema.NewProperties()
	auto.Set("auto_handle_cookies", &jsonschema.Schema{Const: true})
	noClear := jsonschema.NewProperties()
	noClear.Set("clear_cookies", &jsonschema.Schema{Const: false})
	// The steps of a step group follow the same rule.
	inGroup := jsonschema.NewProperties()
	inGroup.Set("clear_cookies", &jsonschema.Schema{Const: false})
	noClear.Set("steps", &jsonschema.Schema{Items: &jsonschema.Schema{Properties: inGroup}})
	steps := jsonschema.NewProperties()
	steps.Set("steps", &jsonschema.Schema{Items: &jsonschema.Schema{Properties: noClear}})
	s.Definitions["Scenario"].DependentSchemas["auto_handle_cookies"] = &jsonschema.Schema{AnyOf: []*jsonschema.Schema{
		{Properties: auto}, {Properties: steps},
	}}
	noHeader := jsonschema.NewProperties()
	noHeader.Set("has_header", &jsonschema.Schema{Const: false})
	csv := jsonschema.NewProperties()
	csv.Set("data_format", &jsonschema.Schema{Const: "csv"})
	s.Definitions["DataConfig"].DependentSchemas = map[string]*jsonschema.Schema{
		"has_header": {AnyOf: []*jsonschema.Schema{{Properties: noHeader}, {Properties: csv}}},
	}
}

// checkSchemaRules adds the check, required-extractor and expected_statuses rules
// that a JSON Schema can state. Every optional key reads its zero value
// ("" or []) as absent, so no optional key gets a pattern, minLength or
// minItems, and enums also accept "". checkTypeRules adds the rules per
// check type. The rules Parse alone applies (one operator per check,
// blank selectors, assert's name and expr, regular expressions,
// comparisons, between order, unique labels) are listed in
// knownSchemaLooser.
func checkSchemaRules(t *testing.T, s *jsonschema.Schema) {
	t.Helper()
	prop := func(def *jsonschema.Schema, name string) *jsonschema.Schema {
		p, ok := def.Properties.Get(name)
		if !ok {
			t.Fatalf("schema has no property %s", name)
		}
		return p
	}
	zero, two := uint64(0), uint64(2)
	// An enum that also takes "" (absent), keeping the string type.
	optionalEnum := func(p *jsonschema.Schema, values []string) {
		enum := make([]any, len(values))
		for i, v := range values {
			enum[i] = v
		}
		p.AnyOf = []*jsonschema.Schema{{Enum: enum}, {MaxLength: &zero}}
	}
	// HTTP status codes, on the items of a list.
	statusCodes := func(p *jsonschema.Schema) {
		if p.Items == nil {
			t.Fatal("status code list has no items schema")
		}
		p.Items.Minimum, p.Items.Maximum = json.Number("100"), json.Number("599")
	}

	check := s.Definitions["Check"]
	optionalEnum(prop(check, "on_fail"), definition.FailModesForTest)
	optionalEnum(prop(check, "is"), definition.JSONKindsForTest)
	for _, k := range []string{"in", "not_in", "between"} {
		statusCodes(prop(check, k))
	}
	prop(check, "between").AnyOf = []*jsonschema.Schema{{MaxItems: &zero}, {MinItems: &two, MaxItems: &two}}
	for _, k := range []string{"exists", "missing", "empty"} {
		prop(check, k).Const = true
	}
	statusCodes(prop(s, "expected_statuses"))

	// A non-empty on_fail on an extractor needs required: true, as in
	// Parse, which reads an empty one as absent.
	extract := s.Definitions["Extract"]
	optionalEnum(prop(extract, "on_fail"), definition.FailModesForTest)
	emptyOnFail := jsonschema.NewProperties()
	emptyOnFail.Set("on_fail", &jsonschema.Schema{MaxLength: &zero})
	needRequired := jsonschema.NewProperties()
	needRequired.Set("required", &jsonschema.Schema{Const: true})
	// A non-empty pick needs type json, regex or html, as in Parse.
	optionalEnum(prop(extract, "pick"), definition.PicksForTest)
	emptyPick := jsonschema.NewProperties()
	emptyPick.Set("pick", &jsonschema.Schema{MaxLength: &zero})
	pickTypes := jsonschema.NewProperties()
	pickTypes.Set("type", &jsonschema.Schema{Enum: []any{"json", "regex", "html"}})
	extract.DependentSchemas = map[string]*jsonschema.Schema{
		"on_fail": {AnyOf: []*jsonschema.Schema{
			{Properties: emptyOnFail},
			{Required: []string{"required"}, Properties: needRequired},
		}},
		"pick": {AnyOf: []*jsonschema.Schema{
			{Properties: emptyPick},
			{Properties: pickTypes},
		}},
	}
	// http.version and tls.min_version read "" as absent. The other rules
	// on http, tls and the step redirect keys (cert and key together, PEM
	// contents, max_redirects only where redirects are followed) are
	// Parse's alone; see knownSchemaLooser.
	optionalEnum(prop(s.Definitions["HTTPOptions"], "version"), definition.HTTPVersionsForTest)
	optionalEnum(prop(s.Definitions["TLSOptions"], "min_version"), definition.TLSVersionsForTest)
}

// checkOperatorKeys returns the Check properties that are operators, in
// property order.
func checkOperatorKeys(check *jsonschema.Schema) []string {
	var keys []string
	for p := check.Properties.Oldest(); p != nil; p = p.Next() {
		switch p.Key {
		case "name", "type", "selector", "on_fail":
		default:
			keys = append(keys, p.Key)
		}
	}
	return keys
}

// checkTypeRules adds to $defs.Check one if/then branch per check type,
// generated from Parse's check rules: the operators the type does not
// take, its selector (described by its phrase), string-only equals and
// contains, a non-empty contains and the on_fail default. A refused
// operator still takes the zero value that Parse reads as absent ([] or
// ""); a scalar or flag is set at any value. It reads the base property
// schemas that checkSchemaRules sets.
func checkTypeRules(t *testing.T, s *jsonschema.Schema) {
	t.Helper()
	check := s.Definitions["Check"]
	rules := definition.CheckRulesForTest()
	types := definition.CheckTypesForTest
	if len(rules) != len(types) {
		t.Fatalf("check rules cover %d types, Parse lists %d", len(rules), len(types))
	}
	for _, name := range types {
		if _, ok := rules[definition.CheckType(name)]; !ok {
			t.Fatalf("no check rule for type %s", name)
		}
	}

	opKeys := checkOperatorKeys(check)
	used := map[string]bool{}
	for ct, r := range rules {
		for _, op := range r.Ops {
			if !slices.Contains(opKeys, op) {
				t.Fatalf("check type %s takes %s, which is not an operator property", ct, op)
			}
			used[op] = true
		}
		switch {
		case r.NoEmptyContains && !r.StringValue:
			t.Fatalf("check type %s refuses an empty contains without string values", ct)
		case r.NoEmptyContains && !slices.Contains(r.Ops, "contains"):
			t.Fatalf("check type %s refuses an empty contains but takes no contains", ct)
		case r.StringValue && !slices.Contains(r.Ops, "equals") && !slices.Contains(r.Ops, "contains"):
			t.Fatalf("check type %s wants string values but takes neither equals nor contains", ct)
		}
	}
	for _, k := range opKeys {
		if !used[k] {
			t.Fatalf("operator %s is taken by no check type", k)
		}
	}

	zero, one := uint64(0), uint64(1)
	scalar := []*jsonschema.Schema{{Type: "string"}, {Type: "number"}, {Type: "boolean"}}
	// forbidden returns the schema that refuses operator k when set.
	forbidden := func(k string) *jsonschema.Schema {
		p, _ := check.Properties.Get(k)
		switch {
		case p.Type == "array":
			return &jsonschema.Schema{MaxItems: &zero}
		case p.Type == "boolean" && p.Const == true:
			return jsonschema.FalseSchema
		case p.Type == "string":
			return &jsonschema.Schema{MaxLength: &zero}
		case p.Type == "" && reflect.DeepEqual(p.AnyOf, scalar):
			return jsonschema.FalseSchema
		}
		t.Fatalf("no forbidden form for check operator %s", k)
		return nil
	}

	for _, name := range types {
		ct := definition.CheckType(name)
		r := rules[ct]
		then := &jsonschema.Schema{Properties: jsonschema.NewProperties()}
		if r.Selector != "" {
			then.Properties.Set("selector", &jsonschema.Schema{MinLength: &one, Description: r.Selector})
			then.Required = []string{"selector"}
		} else {
			then.Properties.Set("selector", &jsonschema.Schema{MaxLength: &zero})
		}
		for _, k := range opKeys {
			switch {
			case !slices.Contains(r.Ops, k):
				then.Properties.Set(k, forbidden(k))
			case r.StringValue && (k == "equals" || k == "contains"):
				str := &jsonschema.Schema{Type: "string"}
				if k == "contains" && r.NoEmptyContains {
					str.MinLength = &one
				}
				then.Properties.Set(k, str)
			}
		}
		then.Properties.Set("on_fail", &jsonschema.Schema{Default: string(definition.Check{Type: ct}.FailMode())})
		is := jsonschema.NewProperties()
		is.Set("type", &jsonschema.Schema{Const: name})
		check.AllOf = append(check.AllOf, &jsonschema.Schema{
			If:   &jsonschema.Schema{Properties: is, Required: []string{"type"}},
			Then: then,
		})
	}
}

// setupTeardownRules adds the run_once and teardown rules a JSON Schema can
// state: not both on one scenario, no weight on either, and at least one
// load scenario. false reads as absent. The rule that no other scenario
// extracts a run_once global is Parse's alone; see knownSchemaLooser.
func setupTeardownRules(t *testing.T, s *jsonschema.Schema) {
	t.Helper()
	scenario := s.Definitions["Scenario"]
	for _, k := range []string{"run_once", "teardown"} {
		if _, ok := scenario.Properties.Get(k); !ok {
			t.Fatalf("schema has no property Scenario.%s", k)
		}
	}
	props := func(kv ...any) *jsonschema.Schema {
		p := jsonschema.NewProperties()
		for i := 0; i < len(kv); i += 2 {
			p.Set(kv[i].(string), kv[i+1].(*jsonschema.Schema))
		}
		return &jsonschema.Schema{Properties: p}
	}
	off := func() *jsonschema.Schema { return &jsonschema.Schema{Const: false} }
	noWeight := func() *jsonschema.Schema { return &jsonschema.Schema{Maximum: json.Number("0")} }
	scenario.DependentSchemas = map[string]*jsonschema.Schema{
		"run_once": {AnyOf: []*jsonschema.Schema{
			props("run_once", off()),
			props("teardown", off(), "weight", noWeight()),
		}},
		"teardown": {AnyOf: []*jsonschema.Schema{
			props("teardown", off()),
			props("weight", noWeight()),
		}},
	}
	list, ok := s.Properties.Get("scenarios")
	if !ok {
		t.Fatal("schema has no property scenarios")
	}
	list.Contains = props("run_once", off(), "teardown", off())
}

// oncePerVURules adds the once_per_vu rules: not on a step of a run_once
// or teardown scenario, and a load scenario needs at least one step
// without it. false reads as absent. It extends the dependentSchemas that
// setupTeardownRules sets, so it runs after it.
func oncePerVURules(t *testing.T, s *jsonschema.Schema) {
	t.Helper()
	if _, ok := s.Definitions["Step"].Properties.Get("once_per_vu"); !ok {
		t.Fatal("schema has no property Step.once_per_vu")
	}
	scenario := s.Definitions["Scenario"]
	notOnce := func() *jsonschema.Schema {
		p := jsonschema.NewProperties()
		p.Set("once_per_vu", &jsonschema.Schema{Const: false})
		return &jsonschema.Schema{Properties: p}
	}
	// No loop in a run_once or teardown scenario: no step group, repeat
	// or foreach.
	setupStep := notOnce()
	for _, k := range []string{"steps", "repeat", "foreach"} {
		setupStep.Properties.Set(k, jsonschema.FalseSchema)
	}
	// In the branch where the flag is on (the last one), every step
	// leaves once_per_vu off and has no loop.
	for _, k := range []string{"run_once", "teardown"} {
		dep, ok := scenario.DependentSchemas[k]
		if !ok || len(dep.AnyOf) != 2 {
			t.Fatalf("Scenario.dependentSchemas.%s is not the two-branch anyOf setupTeardownRules writes", k)
		}
		on := dep.AnyOf[1]
		if on.Properties == nil {
			on.Properties = jsonschema.NewProperties()
		}
		on.Properties.Set("steps", &jsonschema.Schema{Items: setupStep})
	}
	// A load scenario (neither flag true) has a step without once_per_vu.
	flag := func(k string) *jsonschema.Schema {
		p := jsonschema.NewProperties()
		p.Set(k, &jsonschema.Schema{Const: true})
		return &jsonschema.Schema{Required: []string{k}, Properties: p}
	}
	steps := jsonschema.NewProperties()
	steps.Set("steps", &jsonschema.Schema{Contains: notOnce()})
	scenario.AnyOf = []*jsonschema.Schema{flag("run_once"), flag("teardown"), {Properties: steps}}
}

// bodyRules adds the body_type rules: body_type from its list ("" reads as
// absent), body_json only with "json", which requires it, fields only with
// "form" or "multipart" and files only with "multipart", which needs one of
// them ({} reads as absent), and a non-empty body only with "raw" or no
// body_type. Unique field names are Parse's alone; see knownSchemaLooser.
func bodyRules(t *testing.T, s *jsonschema.Schema) {
	t.Helper()
	request := s.Definitions["Request"]
	for _, k := range []string{"body", "body_type", "body_json", "fields", "files", "body_base64"} {
		if _, ok := request.Properties.Get(k); !ok {
			t.Fatalf("schema has no property Request.%s", k)
		}
	}
	zero, one := uint64(0), uint64(1)
	bodyType, _ := request.Properties.Get("body_type")
	enum := make([]any, len(definition.BodyTypesForTest))
	for i, v := range definition.BodyTypesForTest {
		enum[i] = v
	}
	bodyType.AnyOf = []*jsonschema.Schema{{Enum: enum}, {MaxLength: &zero}}

	// prop returns a schema whose property k has the schema v, requiring
	// k when required is set.
	prop := func(k string, v *jsonschema.Schema, required bool) *jsonschema.Schema {
		p := jsonschema.NewProperties()
		p.Set(k, v)
		s := &jsonschema.Schema{Properties: p}
		if required {
			s.Required = []string{k}
		}
		return s
	}
	is := func(v definition.BodyType) *jsonschema.Schema { return &jsonschema.Schema{Const: string(v)} }
	request.DependentSchemas = map[string]*jsonschema.Schema{
		"body": {AnyOf: []*jsonschema.Schema{
			prop("body", &jsonschema.Schema{MaxLength: &zero}, false),
			prop("body_type", &jsonschema.Schema{Enum: []any{"", string(definition.BodyTypeRaw)}}, false),
		}},
		"body_type": {AllOf: []*jsonschema.Schema{
			{AnyOf: []*jsonschema.Schema{
				prop("body_type", &jsonschema.Schema{Not: is(definition.BodyTypeJSON)}, false),
				{Required: []string{"body_json"}},
			}},
			// multipart needs a field or a file; {} reads as absent.
			{AnyOf: []*jsonschema.Schema{
				prop("body_type", &jsonschema.Schema{Not: is(definition.BodyTypeMultipart)}, false),
				prop("fields", &jsonschema.Schema{MinProperties: &one}, true),
				prop("files", &jsonschema.Schema{MinProperties: &one}, true),
			}},
		}},
		"body_json": prop("body_type", is(definition.BodyTypeJSON), true),
		"fields": {AnyOf: []*jsonschema.Schema{
			prop("fields", &jsonschema.Schema{MaxProperties: &zero}, false),
			prop("body_type", &jsonschema.Schema{Enum: []any{string(definition.BodyTypeForm), string(definition.BodyTypeMultipart)}}, true),
		}},
		"files": {AnyOf: []*jsonschema.Schema{
			prop("files", &jsonschema.Schema{MaxProperties: &zero}, false),
			prop("body_type", is(definition.BodyTypeMultipart), true),
		}},
		"body_base64": {AnyOf: []*jsonschema.Schema{
			prop("body_base64", &jsonschema.Schema{MaxLength: &zero}, false),
			{AllOf: []*jsonschema.Schema{
				prop("body_type", &jsonschema.Schema{Enum: []any{"", string(definition.BodyTypeRaw)}}, false),
				prop("body", &jsonschema.Schema{MaxLength: &zero}, false),
			}},
		}},
	}

	// A file has path or content_base64, not both; "" reads as absent.
	file := s.Definitions["FilePart"]
	file.OneOf = []*jsonschema.Schema{
		prop("path", &jsonschema.Schema{MinLength: &one}, true),
		prop("content_base64", &jsonschema.Schema{MinLength: &one}, true),
	}
}

// responseRules adds the response_type enum ("" reads as absent). Which
// checks and extractors response_type and discard_body allow is Parse's
// rule alone; see knownSchemaLooser.
func responseRules(t *testing.T, s *jsonschema.Schema) {
	t.Helper()
	p, ok := s.Definitions["Step"].Properties.Get("response_type")
	if !ok {
		t.Fatal("schema has no property Step.response_type")
	}
	zero := uint64(0)
	enum := make([]any, len(definition.ResponseTypesForTest))
	for i, v := range definition.ResponseTypesForTest {
		enum[i] = v
	}
	p.AnyOf = []*jsonschema.Schema{{Enum: enum}, {MaxLength: &zero}}
}

// thresholdSchema describes a threshold: the expression string, or the
// object form reflected from the ThresholdConfig struct (with its field
// comments).
func thresholdSchema(t *testing.T, typ reflect.Type) *jsonschema.Schema {
	t.Helper()
	r := &jsonschema.Reflector{RequiredFromJSONSchemaTags: true, ExpandedStruct: true}
	if err := r.AddGoComments("github.com/volt-test/contract/definition", "./"); err != nil {
		t.Fatal(err)
	}
	obj := r.ReflectFromType(typ)
	obj.Version, obj.ID, obj.Definitions = "", "", nil
	obj.Description = "The expression with abort settings."
	// A non-empty delay_abort needs abort_on_fail: true, as in Parse,
	// which reads an empty one as absent.
	zero, one := uint64(0), uint64(1)
	emptyDelay := jsonschema.NewProperties()
	emptyDelay.Set("delay_abort", &jsonschema.Schema{MaxLength: &zero})
	needAbort := jsonschema.NewProperties()
	needAbort.Set("abort_on_fail", &jsonschema.Schema{Const: true})
	obj.DependentSchemas = map[string]*jsonschema.Schema{
		"delay_abort": {AnyOf: []*jsonschema.Schema{
			{Properties: emptyDelay},
			{Required: []string{"abort_on_fail"}, Properties: needAbort},
		}},
	}
	expr := &jsonschema.Schema{
		Type:        "string",
		MinLength:   &one,
		Description: "The expression alone, e.g. \"p95 < 500ms\".",
	}
	return &jsonschema.Schema{OneOf: []*jsonschema.Schema{expr, obj}}
}

func TestSchemaUpToDate(t *testing.T) {
	got := generateSchema(t)
	if *update {
		if err := os.MkdirAll(filepath.Dir(schemaPath), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(schemaPath, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatalf("%v (run: go test ./definition -run TestSchema -update)", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s is stale; run: go test ./definition -run TestSchema -update", schemaPath)
	}
}

func compileSchema(t testing.TB) *validator.Schema {
	t.Helper()
	f, err := os.Open(schemaPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	doc, err := validator.UnmarshalJSON(f)
	if err != nil {
		t.Fatal(err)
	}
	c := validator.NewCompiler()
	if err := c.AddResource(schemaID, doc); err != nil {
		t.Fatal(err)
	}
	s, err := c.Compile(schemaID)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func validateAgainstSchema(t testing.TB, s *validator.Schema, data []byte) error {
	t.Helper()
	inst, err := validator.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return s.Validate(inst)
}

// knownSchemaLooser lists invalid fixtures that the schema accepts although
// Parse rejects them: rules JSON Schema cannot express (or that are not
// worth expressing). Any other disagreement fails the test.
var knownSchemaLooser = map[string]string{
	"type_integer_with_decimal_point.json":     "JSON Schema integer accepts 1.0; Parse wants an integer literal",
	"structure_load_both.json":                 "the schema does not forbid virtual_users/duration next to stages",
	"structure_duplicate_scenario.json":        "names must be unique",
	"structure_duplicate_step.json":            "names must be unique",
	"structure_relative_url_no_base.json":      "a path URL needs target.base_url",
	"structure_bad_url.json":                   "URL forms",
	"structure_bad_base_url.json":              "base_url forms",
	"structure_bad_duration.json":              "durations are plain strings in the schema",
	"structure_zero_duration.json":             "durations are plain strings in the schema",
	"structure_stage_zero_duration.json":       "durations are plain strings in the schema",
	"structure_whitespace_name.json":           "the schema's \\S is ASCII-only; Parse trims Unicode spaces",
	"structure_threshold_bad_expr.json":        "threshold expressions are plain strings in the schema",
	"structure_threshold_step_iterations.json": "the schema does not know which metrics a step allows",
	"structure_threshold_negative_delay.json":  "durations are plain strings in the schema",

	"structure_check_no_operator.json":                "exactly one operator per check, counting only non-empty keys",
	"structure_check_two_operators.json":              "exactly one operator per check, counting only non-empty keys",
	"structure_check_blank_selector.json":             "the schema refuses only an empty selector; Parse also trims white space",
	"structure_check_bad_regex.json":                  "regular expressions are plain strings in the schema",
	"structure_check_bad_comparison.json":             "count, size and duration comparisons are plain strings in the schema",
	"structure_check_between_reversed.json":           "between [low, high] needs low <= high",
	"structure_check_duplicate_label.json":            "check labels must be unique in a step",
	"structure_check_duplicate_name.json":             "check labels must be unique in a step",
	"structure_check_header_label_collision.json":     "check labels must be unique in a step; header labels omit the value",
	"structure_check_label_cut_collision.json":        "check labels must be unique in a step, after the cut to 128 bytes",
	"structure_check_duplicate_required_extract.json": "a required extractor's label, extract <variable_name>, must be unique in a step",
	"type_check_equals_out_of_range.json":             "JSON Schema numbers have no range; Parse rejects equals and contains outside float64 range",

	"structure_step_max_redirects_not_followed.json": "max_redirects needs redirects followed for the step, a rule across the test and step levels",
	"structure_step_max_redirects_inherits_off.json": "max_redirects needs redirects followed for the step, a rule across the test and step levels",
	"structure_tls_key_without_cert.json":            "client_cert and client_key go together, and \"\" counts as absent",
	"structure_tls_cert_without_key.json":            "client_cert and client_key go together, and \"\" counts as absent",
	"structure_tls_cert_not_pem.json":                "PEM contents are plain strings in the schema",
	"structure_tls_ca_wrong_block.json":              "PEM contents are plain strings in the schema",
	"structure_tls_blank_path.json":                  "optional keys take no pattern; a blank path is a Parse rule",
	"structure_tls_path_with_newline.json":           "optional keys take no pattern; a line break in a path is a Parse rule",

	"structure_load_time_unit_zero.json":                       "durations are plain strings in the schema",
	"structure_load_rate_duration_zero.json":                   "durations are plain strings in the schema",
	"structure_load_ramping_stage_zero_duration.json":          "durations are plain strings in the schema",
	"structure_load_max_virtual_users_below_preallocated.json": "max_virtual_users >= preallocated_virtual_users compares two keys",
	"structure_load_stop_grace_negative.json":                  "durations are plain strings in the schema",

	"structure_run_once_global_extracted.json":   "a run_once global extracted by another scenario compares extractors across scenarios",
	"structure_run_once_global_by_run_once.json": "a run_once global extracted by another scenario compares extractors across scenarios",

	"structure_think_time_reversed.json":        "durations are plain strings in the schema",
	"structure_think_time_whitespace.json":      "durations are plain strings in the schema",
	"structure_think_time_missing_unit.json":    "durations are plain strings in the schema",
	"structure_think_time_negative_min.json":    "durations are plain strings in the schema",
	"structure_think_time_trailing_hyphen.json": "durations are plain strings in the schema",

	"structure_fields_duplicate.json": "JSON Schema reads an object with a duplicate key as its last member; Parse rejects a form field name used twice",

	"structure_headers_host_two_values.json":             "header values are strings or arrays in the schema; the Host rule matches the name in any case",
	"structure_headers_host_twice.json":                  "the schema matches header names exactly; the case-insensitive Host rule is kept to Parse",
	"structure_multipart_content_type.json":              "the schema matches header names exactly; the case-insensitive Content-Type rule is kept to Parse",
	"structure_multipart_field_name_line_break.json":     "fields names may hold line breaks with form; the multipart-only rule is Parse's",
	"structure_files_name_line_break.json":               "file names share the multipart part-name rule with fields, whose names may hold line breaks with form; the rule is Parse's",
	"structure_files_also_field.json":                    "a name used in both fields and files compares the keys of two objects",
	"structure_files_blank_path.json":                    "optional keys take no pattern; a blank path is a Parse rule",
	"structure_files_path_line_break.json":               "optional keys take no pattern; a line break in a path is a Parse rule",
	"structure_files_filename_line_break.json":           "optional keys take no pattern; control characters in a file name are a Parse rule",
	"structure_files_content_type_nul.json":              "optional keys take no pattern; control characters in a media type are a Parse rule",
	"structure_files_bad_content_type.json":              "media types are plain strings in the schema",
	"structure_files_bad_base64.json":                    "base64 values are plain strings in the schema",
	"structure_binary_line_break.json":                   "base64 values are plain strings in the schema",
	"structure_binary_bad_length.json":                   "base64 values are plain strings in the schema",
	"structure_discard_body_contains.json":               "which checks and extractors read the body is Parse's rule",
	"structure_discard_body_json_reader.json":            "which checks and extractors read the body is Parse's rule",
	"structure_discard_body_html_reader.json":            "which checks and extractors read the body is Parse's rule",
	"structure_discard_body_regex_extractor.json":        "which checks and extractors read the body is Parse's rule",
	"structure_discard_body_json_extractor.json":         "which checks and extractors read the body is Parse's rule",
	"structure_response_type_binary_json_reader.json":    "which checks and extractors read the body as text is Parse's rule",
	"structure_response_type_binary_html_extractor.json": "which checks and extractors read the body as text is Parse's rule",
	"structure_request_timeout_zero.json":                "durations are plain strings in the schema",
	"structure_request_timeout_bad.json":                 "durations are plain strings in the schema",
	"structure_http_max_body_size_bad.json":              "sizes are plain strings in the schema",
	"structure_http_max_body_size_zero.json":             "sizes are plain strings in the schema",
	"structure_http_max_body_size_too_big.json":          "sizes are plain strings in the schema",
	"structure_http_connect_timeout_zero.json":           "durations are plain strings in the schema",
	"structure_http_tls_handshake_timeout_negative.json": "durations are plain strings in the schema",
	"structure_http_response_header_timeout_bad.json":    "durations are plain strings in the schema",

	"structure_start_at_zero.json": "durations are plain strings in the schema",
	"structure_start_at_bad.json":  "durations are plain strings in the schema",

	"structure_dynamic_expr_unterminated.json":    "templates are plain strings in the schema; where a ${expr: ...} ends is Parse's rule",
	"structure_dynamic_expr_empty.json":           "templates are plain strings in the schema; where a ${expr: ...} ends is Parse's rule",
	"structure_env_name_invalid.json":             "templates are plain strings in the schema; which ${env.*} names the engine reads is Parse's rule",
	"structure_dynamic_group_duplicate_name.json": "names must be unique, counting step groups and the steps inside them",
	"structure_dynamic_assert_no_expr.json":       "assert's required expr is Parse's rule",
	"structure_dynamic_discard_body_assert.json":  "which checks and extractors read the body is Parse's rule",
	"structure_dynamic_group_discard_body.json":   "which checks and extractors read the body is Parse's rule",
}

// TestSchemaAgreesWithParse checks that the schema and Parse agree on
// every v2 fixture: both accept valid/*, both reject invalid/* except the
// known cases where the schema is looser.
func TestSchemaAgreesWithParse(t *testing.T) {
	s := compileSchema(t)
	for _, f := range fixtures(t, "v2/valid") {
		t.Run(filepath.Base(f), func(t *testing.T) {
			data := readFile(t, f)
			if err := validateAgainstSchema(t, s, data); err != nil {
				t.Errorf("schema rejects a valid definition: %v", err)
			}
			if _, err := definition.Parse(data); err != nil {
				t.Errorf("Parse rejects a valid definition: %v", err)
			}
		})
	}
	seen := map[string]bool{}
	kinds := map[string]int{}
	for _, f := range fixtures(t, "v2/invalid") {
		name := filepath.Base(f)
		kind, _, _ := strings.Cut(name, "_")
		kinds[kind]++
		t.Run(name, func(t *testing.T) {
			data := readFile(t, f)
			_, err := definition.Parse(data)
			switch kind {
			case "unknown":
				var ufe *definition.UnknownFieldError
				if !errors.As(err, &ufe) {
					t.Errorf("Parse error = %v, want *UnknownFieldError", err)
				}
			case "type", "structure":
				var ve *definition.ValidationError
				if !errors.As(err, &ve) {
					t.Errorf("Parse error = %v, want *ValidationError", err)
				}
			default:
				t.Fatalf("invalid fixture %s must start with unknown_, type_ or structure_", name)
			}
			schemaErr := validateAgainstSchema(t, s, data)
			if _, looser := knownSchemaLooser[name]; looser {
				seen[name] = true
				if schemaErr != nil {
					t.Errorf("listed in knownSchemaLooser but the schema rejects it; remove it from the list: %v", schemaErr)
				}
				return
			}
			if schemaErr == nil {
				t.Error("schema accepts a definition Parse rejects (add a schema rule, or list it in knownSchemaLooser with a reason)")
			}
		})
	}
	for name := range knownSchemaLooser {
		if !seen[name] {
			t.Errorf("knownSchemaLooser lists missing fixture %s", name)
		}
	}
	for _, k := range []string{"unknown", "type", "structure"} {
		if kinds[k] == 0 {
			t.Errorf("no %s_* fixtures", k)
		}
	}
}

// requireSchemaAccepts fails when the schema rejects a document that Parse
// accepted as v2. The documented exceptions are the dispatch-only download
// URLs, a data source's data_download_url and a multipart file's
// download_url, which Parse accepts (the backend sets them at dispatch) and
// the schema leaves out.
func requireSchemaAccepts(t testing.TB, s *validator.Schema, data []byte) {
	t.Helper()
	if bytes.Contains(data, []byte("download_url")) {
		return
	}
	inst, err := validator.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Validate(inst); err != nil {
		t.Fatalf("schema rejects a definition Parse accepts as v2: %v\n%s", err, data)
	}
}

// TestSchemaShape pins the properties of the schema that consumers rely on.
func TestSchemaShape(t *testing.T) {
	var s map[string]any
	if err := json.Unmarshal(readFile(t, schemaPath), &s); err != nil {
		t.Fatal(err)
	}
	if s["$id"] != schemaID {
		t.Errorf("$id = %v", s["$id"])
	}
	if s["additionalProperties"] != false {
		t.Error("top level allows additional properties")
	}
	if !contains(s["required"], "schema_version") || !contains(s["required"], "name") || !contains(s["required"], "scenarios") {
		t.Errorf("required = %v", s["required"])
	}
	if _, ok := s["anyOf"]; !ok {
		t.Error("top level has no anyOf for the load model")
	}
	props := s["properties"].(map[string]any)
	sv := props["schema_version"].(map[string]any)
	if sv["type"] != "string" || !reflect.DeepEqual(sv["enum"], []any{"2.0"}) {
		t.Errorf("schema_version = %v", sv)
	}
	defs := s["$defs"].(map[string]any)
	for name, d := range defs {
		def := d.(map[string]any)
		if name == "Threshold" {
			continue // a union, checked below
		}
		if def["additionalProperties"] != false {
			t.Errorf("$defs.%s allows additional properties", name)
		}
	}
	// A threshold is a string or a closed object with a required expr.
	th := defs["Threshold"].(map[string]any)
	branches, _ := th["oneOf"].([]any)
	if len(branches) != 2 {
		t.Fatalf("$defs.Threshold = %v, want a oneOf of two", th)
	}
	str, obj := branches[0].(map[string]any), branches[1].(map[string]any)
	if str["type"] != "string" || obj["type"] != "object" || obj["additionalProperties"] != false ||
		!contains(obj["required"], "expr") {
		t.Errorf("$defs.Threshold branches = %v, %v", str, obj)
	}
	var keys []string
	for k := range obj["properties"].(map[string]any) {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if want := []string{"abort_on_fail", "delay_abort", "expr"}; !reflect.DeepEqual(keys, want) {
		t.Errorf("threshold object keys = %q, want %q", keys, want)
	}
	for _, at := range []map[string]any{props, defs["Scenario"].(map[string]any)["properties"].(map[string]any),
		defs["Step"].(map[string]any)["properties"].(map[string]any)} {
		items := at["thresholds"].(map[string]any)["items"].(map[string]any)
		if items["$ref"] != "#/$defs/Threshold" {
			t.Errorf("thresholds items = %v", items)
		}
	}
	// No v1-only or dispatch-only key appears anywhere in the schema.
	raw := string(readFile(t, schemaPath))
	for _, k := range []string{"weights", "report_type", "cloud", "api_key", "cloud_timeout",
		"existing_test_id", "skip_lookup", "validate", "\"header\"", "data_download_url", "download_url", "expected"} {
		if strings.Contains(raw, "\""+strings.Trim(k, "\"")+"\":") {
			t.Errorf("schema contains %s", k)
		}
	}

	enum := func(def, prop string) []string {
		p := defs[def].(map[string]any)["properties"].(map[string]any)[prop].(map[string]any)
		var out []string
		for _, v := range p["enum"].([]any) {
			out = append(out, v.(string))
		}
		sort.Strings(out)
		return out
	}
	sorted := func(in []string) []string {
		out := append([]string(nil), in...)
		sort.Strings(out)
		return out
	}
	if got, want := enum("Extract", "type"), sorted(definition.ExtractTypesForTest); !reflect.DeepEqual(got, want) {
		t.Errorf("schema extract types %q != Parse %q", got, want)
	}
	if got, want := enum("DataConfig", "mode"), sorted(definition.DataModesForTest); !reflect.DeepEqual(got, want) {
		t.Errorf("schema data modes %q != Parse %q", got, want)
	}
	if got, want := enum("DataConfig", "data_format"), sorted(definition.DataFormatsForTest); !reflect.DeepEqual(got, want) {
		t.Errorf("schema data formats %q != Parse %q", got, want)
	}
	if got, want := enum("Check", "type"), sorted(definition.CheckTypesForTest); !reflect.DeepEqual(got, want) {
		t.Errorf("schema check types %q != Parse %q", got, want)
	}
	// Optional enums also take "" (absent): anyOf [{enum}, {maxLength: 0}].
	optionalEnum := func(def, prop string) []string {
		p := defs[def].(map[string]any)["properties"].(map[string]any)[prop].(map[string]any)
		if p["type"] != "string" {
			t.Errorf("$defs.%s.%s type = %v, want string", def, prop, p["type"])
		}
		branches, _ := p["anyOf"].([]any)
		if len(branches) != 2 || !reflect.DeepEqual(branches[1], map[string]any{"maxLength": 0.0}) {
			t.Errorf("$defs.%s.%s anyOf = %v, want [{enum}, {maxLength: 0}]", def, prop, p["anyOf"])
			return nil
		}
		var out []string
		for _, v := range branches[0].(map[string]any)["enum"].([]any) {
			out = append(out, v.(string))
		}
		sort.Strings(out)
		return out
	}
	if got, want := optionalEnum("Check", "on_fail"), sorted(definition.FailModesForTest); !reflect.DeepEqual(got, want) {
		t.Errorf("schema check on_fail %q != Parse %q", got, want)
	}
	if got, want := optionalEnum("Check", "is"), sorted(definition.JSONKindsForTest); !reflect.DeepEqual(got, want) {
		t.Errorf("schema check is %q != Parse %q", got, want)
	}
	if got, want := optionalEnum("Extract", "on_fail"), sorted(definition.FailModesForTest); !reflect.DeepEqual(got, want) {
		t.Errorf("schema extract on_fail %q != Parse %q", got, want)
	}
	if got, want := optionalEnum("Extract", "pick"), sorted(definition.PicksForTest); !reflect.DeepEqual(got, want) {
		t.Errorf("schema extract pick %q != Parse %q", got, want)
	}
	if got, want := optionalEnum("HTTPOptions", "version"), sorted(definition.HTTPVersionsForTest); !reflect.DeepEqual(got, want) {
		t.Errorf("schema http version %q != Parse %q", got, want)
	}
	if got, want := optionalEnum("TLSOptions", "min_version"), sorted(definition.TLSVersionsForTest); !reflect.DeepEqual(got, want) {
		t.Errorf("schema tls min_version %q != Parse %q", got, want)
	}

	if got, want := enum("Load", "type"), sorted(definition.LoadTypesForTest); !reflect.DeepEqual(got, want) {
		t.Errorf("schema load types %q != Parse %q", got, want)
	}

	if got, want := optionalEnum("Request", "body_type"), sorted(definition.BodyTypesForTest); !reflect.DeepEqual(got, want) {
		t.Errorf("schema request body_type %q != Parse %q", got, want)
	}
	if got, want := optionalEnum("Step", "response_type"), sorted(definition.ResponseTypesForTest); !reflect.DeepEqual(got, want) {
		t.Errorf("schema step response_type %q != Parse %q", got, want)
	}

	checkShape(t, props, defs)
	stepGroupShape(t, defs)
	httpTLSShape(t, props, defs)
	loadShape(t, s, defs)
	bodyShape(t, defs)
}

// stepGroupShape pins the split between leaf steps and step groups.
func stepGroupShape(t *testing.T, defs map[string]any) {
	t.Helper()
	obj := func(v any) map[string]any { m, _ := v.(map[string]any); return m }
	keys := func(m map[string]any) []string {
		var out []string
		for k := range m {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}
	step, group := obj(defs["Step"]), obj(defs["StepGroup"])
	sp := obj(step["properties"])
	if _, ok := sp["steps"]; ok {
		t.Error("$defs.Step has steps; a leaf step has none")
	}
	for _, k := range []string{"skip_if", "only_if", "repeat", "foreach"} {
		if _, ok := sp[k]; !ok {
			t.Errorf("$defs.Step has no %s", k)
		}
	}
	if !reflect.DeepEqual(step["required"], []any{"name", "request"}) {
		t.Errorf("step required = %v", step["required"])
	}
	if got := keys(obj(group["properties"])); !reflect.DeepEqual(got, []string{"name", "repeat", "steps"}) {
		t.Errorf("step group keys = %q", got)
	}
	if !reflect.DeepEqual(group["required"], []any{"name", "repeat", "steps"}) {
		t.Errorf("step group required = %v", group["required"])
	}
	inner := obj(obj(obj(group["properties"])["steps"])["items"])
	wantInner := map[string]any{"allOf": []any{
		map[string]any{"$ref": "#/$defs/Step"},
		map[string]any{"properties": map[string]any{"repeat": false, "foreach": false, "once_per_vu": map[string]any{"const": false}}},
	}}
	if !reflect.DeepEqual(inner, wantInner) {
		t.Errorf("step group items = %v, want %v", inner, wantInner)
	}
	items := obj(obj(obj(obj(defs["Scenario"])["properties"])["steps"])["items"])
	wantItems := map[string]any{"if": map[string]any{"required": []any{"steps"}},
		"then": map[string]any{"$ref": "#/$defs/StepGroup"}, "else": map[string]any{"$ref": "#/$defs/Step"}}
	if !reflect.DeepEqual(items, wantItems) {
		t.Errorf("scenario steps items = %v, want %v", items, wantItems)
	}
	repeat := obj(obj(defs["Repeat"])["properties"])
	if m := obj(repeat["max"]); m["minimum"] != 1.0 || m["maximum"] != 1000.0 {
		t.Errorf("repeat max = %v, want 1 to 1000", m)
	}
}

// bodyShape pins the schema of the request body keys.
func bodyShape(t *testing.T, defs map[string]any) {
	t.Helper()
	obj := func(v any) map[string]any { m, _ := v.(map[string]any); return m }
	request := obj(defs["Request"])
	rp := obj(request["properties"])
	var keys []string
	for k := range rp {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if want := []string{"body", "body_base64", "body_json", "body_type", "fields", "files", "headers", "method", "timeout", "url"}; !reflect.DeepEqual(keys, want) {
		t.Errorf("request keys = %q, want %q", keys, want)
	}
	if !reflect.DeepEqual(request["required"], []any{"method", "url"}) {
		t.Errorf("request required = %v", request["required"])
	}
	wantJSON := []any{map[string]any{"type": "object"}, map[string]any{"type": "array"}}
	if got := obj(rp["body_json"])["anyOf"]; !reflect.DeepEqual(got, wantJSON) {
		t.Errorf("body_json anyOf = %v, want %v", got, wantJSON)
	}
	if _, ok := obj(rp["body_json"])["type"]; ok {
		t.Error("body_json has a type next to its anyOf")
	}
	fields := obj(rp["fields"])
	if fields["type"] != "object" || !reflect.DeepEqual(fields["additionalProperties"], map[string]any{"type": "string"}) {
		t.Errorf("fields = %v, want an object of strings", fields)
	}
	for _, k := range []string{"body", "body_type", "body_json", "fields", "files", "body_base64", "timeout"} {
		for _, rule := range []string{"pattern", "minLength", "minItems", "minProperties"} {
			if _, ok := obj(rp[k])[rule]; ok {
				t.Errorf("request %s has %s; a zero value must stay valid", k, rule)
			}
		}
	}
	deps := obj(request["dependentSchemas"])
	var depKeys []string
	for k := range deps {
		depKeys = append(depKeys, k)
	}
	sort.Strings(depKeys)
	if want := []string{"body", "body_base64", "body_json", "body_type", "fields", "files"}; !reflect.DeepEqual(depKeys, want) {
		t.Errorf("request dependentSchemas = %q, want %q", depKeys, want)
	}

	// A header value is a string or a non-empty array of strings.
	wantHeader := map[string]any{"anyOf": []any{
		map[string]any{"type": "string"},
		map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "minItems": 1.0},
	}}
	headers := obj(rp["headers"])
	if headers["type"] != "object" || !reflect.DeepEqual(headers["additionalProperties"], wantHeader) {
		t.Errorf("headers = %v, want an object of %v", headers, wantHeader)
	}
	files := obj(rp["files"])
	if files["type"] != "object" || !reflect.DeepEqual(files["additionalProperties"], map[string]any{"$ref": "#/$defs/FilePart"}) {
		t.Errorf("files = %v, want an object of FilePart", files)
	}
	file := obj(defs["FilePart"])
	var fileKeys []string
	for k := range obj(file["properties"]) {
		fileKeys = append(fileKeys, k)
	}
	sort.Strings(fileKeys)
	if want := []string{"content_base64", "content_type", "filename", "path"}; !reflect.DeepEqual(fileKeys, want) {
		t.Errorf("file keys = %q, want %q", fileKeys, want)
	}
	if _, ok := file["required"]; ok {
		t.Error("$defs.FilePart has required keys; \"\" reads as absent, so the oneOf decides")
	}
	if branches, _ := file["oneOf"].([]any); len(branches) != 2 {
		t.Errorf("$defs.FilePart oneOf = %v, want path or content_base64", file["oneOf"])
	}
}

// loadShape pins the schema of the load object.
func loadShape(t *testing.T, s, defs map[string]any) {
	t.Helper()
	obj := func(v any) map[string]any { m, _ := v.(map[string]any); return m }
	keys := func(m map[string]any) []string {
		var out []string
		for k := range m {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}
	topLoad := obj(obj(s["properties"])["load"])
	if got := topLoad["$ref"]; got != "#/$defs/Load" {
		t.Errorf("load $ref = %v", got)
	}
	// The test level takes the arrival-rate types only, and its stop_grace
	// is the top-level key.
	wantTop := map[string]any{"type": map[string]any{"enum": []any{"rate", "ramping_rate"}}, "stop_grace": map[string]any{"maxLength": 0.0}}
	if got := topLoad["properties"]; !reflect.DeepEqual(got, wantTop) {
		t.Errorf("top-level load properties = %v, want %v", got, wantTop)
	}
	if got := obj(obj(obj(defs["Scenario"])["properties"])["load"])["$ref"]; got != "#/$defs/Load" {
		t.Errorf("scenario load $ref = %v", got)
	}
	load := obj(defs["Load"])
	want := []string{"duration", "initial_virtual_users", "max_virtual_users", "preallocated_virtual_users", "ramp_down_grace", "rate",
		"stages", "stop_grace", "time_unit", "type", "virtual_users"}
	if got := keys(obj(load["properties"])); !reflect.DeepEqual(got, want) {
		t.Errorf("load keys = %q, want %q", got, want)
	}
	// preallocated_virtual_users is required by the arrival-rate branches only.
	if !reflect.DeepEqual(load["required"], []any{"type"}) {
		t.Errorf("load required = %v", load["required"])
	}
	if got := keys(obj(obj(defs["RateStage"])["properties"])); !reflect.DeepEqual(got, []string{"duration", "target"}) {
		t.Errorf("rate stage keys = %q", got)
	}
	branches, _ := load["anyOf"].([]any)
	var types []string
	for _, b := range branches {
		types = append(types, obj(obj(obj(b)["properties"])["type"])["const"].(string))
	}
	if want := []string{"rate", "ramping_rate", "constant", "stages"}; !reflect.DeepEqual(types, want) {
		t.Errorf("load anyOf types = %q, want one branch per type %q", types, want)
	}
	if branches, _ := s["anyOf"].([]any); len(branches) != 4 {
		t.Errorf("top-level anyOf = %v, want stages, virtual_users, load and every load scenario with its own load", s["anyOf"])
	}
	deps := obj(obj(defs["Scenario"])["dependentSchemas"])
	wantStart := map[string]any{"anyOf": []any{
		map[string]any{"properties": map[string]any{"start_at": map[string]any{"maxLength": 0.0}}},
		map[string]any{"required": []any{"load"}},
	}}
	if got := deps["start_at"]; !reflect.DeepEqual(got, wantStart) {
		t.Errorf("scenario dependentSchemas.start_at = %v, want %v", got, wantStart)
	}
	if _, ok := deps["load"]; !ok {
		t.Error("scenario has no dependentSchemas.load")
	}
}

// httpTLSShape pins the schema of the http and tls objects and the step
// redirect keys.
func httpTLSShape(t *testing.T, props, defs map[string]any) {
	t.Helper()
	obj := func(v any) map[string]any { m, _ := v.(map[string]any); return m }
	keys := func(m map[string]any) []string {
		var out []string
		for k := range m {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}
	for k, ref := range map[string]string{"http": "#/$defs/HTTPOptions", "tls": "#/$defs/TLSOptions"} {
		if got := obj(props[k])["$ref"]; got != ref {
			t.Errorf("%s $ref = %v, want %s", k, got, ref)
		}
	}
	httpDef, tlsDef := obj(defs["HTTPOptions"]), obj(defs["TLSOptions"])
	hp, tp := obj(httpDef["properties"]), obj(tlsDef["properties"])
	if got, want := keys(hp), []string{"connect_timeout", "discard_bodies", "follow_redirects", "max_body_size", "max_redirects",
		"response_header_timeout", "tls_handshake_timeout", "version"}; !reflect.DeepEqual(got, want) {
		t.Errorf("http keys = %q, want %q", got, want)
	}
	if got, want := keys(tp), []string{"ca_cert", "client_cert", "client_key", "insecure_skip_verify", "min_version"}; !reflect.DeepEqual(got, want) {
		t.Errorf("tls keys = %q, want %q", got, want)
	}
	for name, def := range map[string]map[string]any{"HTTPOptions": httpDef, "TLSOptions": tlsDef} {
		if _, ok := def["required"]; ok {
			t.Errorf("$defs.%s has required keys; every key is optional", name)
		}
		if _, ok := def["dependentSchemas"]; ok {
			t.Errorf("$defs.%s has dependentSchemas; \"\" reads as absent, so pairing is Parse's rule", name)
		}
	}
	for _, k := range []string{"client_cert", "client_key", "ca_cert"} {
		if p := obj(tp[k]); p["type"] != "string" || len(p) != 2 {
			t.Errorf("tls %s = %v, want a plain string with a description", k, p)
		}
	}
	if p := obj(tp["insecure_skip_verify"]); p["type"] != "boolean" {
		t.Errorf("tls insecure_skip_verify = %v", p)
	}
	sp := obj(obj(defs["Step"])["properties"])
	for at, p := range map[string]map[string]any{"http": hp, "step": sp} {
		if f := obj(p["follow_redirects"]); f["type"] != "boolean" || f["const"] != nil {
			t.Errorf("%s follow_redirects = %v, want a boolean (false is meaningful)", at, f)
		}
		if m := obj(p["max_redirects"]); m["type"] != "integer" || m["minimum"] != 0.0 || m["maximum"] != nil {
			t.Errorf("%s max_redirects = %v, want an integer, minimum 0, no maximum", at, m)
		}
	}
	// Optional keys read "" as absent, so none may demand content.
	opt := map[string]any{"step.follow_redirects": sp["follow_redirects"], "step.max_redirects": sp["max_redirects"]}
	for k, v := range hp {
		opt["http."+k] = v
	}
	for k, v := range tp {
		opt["tls."+k] = v
	}
	for k, v := range opt {
		for _, rule := range []string{"pattern", "minLength", "minItems"} {
			if _, ok := obj(v)[rule]; ok {
				t.Errorf("%s has %s; a zero value must stay valid", k, rule)
			}
		}
	}
	if sc := obj(obj(defs["Scenario"])["properties"]); sc["follow_redirects"] != nil || sc["max_redirects"] != nil {
		t.Error("scenarios have redirect keys; there is no scenario level")
	}
	if req := obj(obj(defs["Request"])["properties"]); req["follow_redirects"] != nil || req["max_redirects"] != nil {
		t.Error("requests have redirect keys; they belong on the step")
	}
}

// checkShape pins the schema of checks, required extractors and
// expected_statuses.
func checkShape(t *testing.T, props, defs map[string]any) {
	t.Helper()
	obj := func(v any) map[string]any { m, _ := v.(map[string]any); return m }
	check := obj(defs["Check"])
	cp := obj(check["properties"])
	var keys []string
	for k := range cp {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	want := []string{"between", "contains", "count", "duration", "empty", "equals", "exists", "expr", "in", "is", "matches",
		"missing", "name", "not_contains", "not_in", "on_fail", "selector", "size", "type"}
	if !reflect.DeepEqual(keys, want) {
		t.Errorf("check keys = %q, want %q", keys, want)
	}
	if !reflect.DeepEqual(check["required"], []any{"type"}) {
		t.Errorf("check required = %v, want only type", check["required"])
	}
	// Optional keys read "" and [] as absent, so none may demand content.
	for k, v := range cp {
		for _, rule := range []string{"pattern", "minLength", "minItems"} {
			if _, ok := obj(v)[rule]; ok {
				t.Errorf("check %s has %s; a zero value must stay valid", k, rule)
			}
		}
	}
	for _, k := range []string{"exists", "missing", "empty"} {
		if p := obj(cp[k]); p["type"] != "boolean" || p["const"] != true {
			t.Errorf("check %s = %v, want boolean const true", k, p)
		}
	}
	for _, k := range []string{"equals", "contains"} {
		var kinds []string
		branches, _ := obj(cp[k])["anyOf"].([]any)
		for _, b := range branches {
			kinds = append(kinds, obj(b)["type"].(string))
		}
		if want := []string{"string", "number", "boolean"}; !reflect.DeepEqual(kinds, want) {
			t.Errorf("check %s kinds = %q, want %q", k, kinds, want)
		}
	}
	codes := map[string]map[string]any{"expected_statuses": obj(props["expected_statuses"])}
	for _, k := range []string{"in", "not_in", "between"} {
		codes[k] = obj(cp[k])
	}
	for k, p := range codes {
		items := obj(p["items"])
		if p["type"] != "array" || items["type"] != "integer" || items["minimum"] != 100.0 || items["maximum"] != 599.0 {
			t.Errorf("%s = %v, want an array of integers from 100 to 599", k, p)
		}
		if _, ok := p["minimum"]; ok {
			t.Errorf("%s has minimum on the array, not on its items", k)
		}
		if _, ok := p["minItems"]; ok {
			t.Errorf("%s has minItems; [] must stay valid", k)
		}
	}
	wantBetween := []any{map[string]any{"maxItems": 0.0}, map[string]any{"minItems": 2.0, "maxItems": 2.0}}
	if got := obj(cp["between"])["anyOf"]; !reflect.DeepEqual(got, wantBetween) {
		t.Errorf("between anyOf = %v, want %v", got, wantBetween)
	}
	// One if/then branch per check type, in Parse's order, picked by type;
	// TestCheckRulesPublished reads the then parts.
	branches, _ := check["allOf"].([]any)
	if len(branches) != len(definition.CheckTypesForTest) {
		t.Fatalf("check allOf has %d branches, want one per type (%d)", len(branches), len(definition.CheckTypesForTest))
	}
	for i, name := range definition.CheckTypesForTest {
		want := map[string]any{
			"properties": map[string]any{"type": map[string]any{"const": name}},
			"required":   []any{"type"},
		}
		b := obj(branches[i])
		if !reflect.DeepEqual(b["if"], want) {
			t.Errorf("check allOf[%d].if = %v, want %v", i, b["if"], want)
		}
		if len(b) != 2 || b["then"] == nil {
			t.Errorf("check allOf[%d] = %v, want only if and then", i, b)
		}
	}

	extract := obj(defs["Extract"])
	ep := obj(extract["properties"])
	if p := obj(ep["required"]); p["type"] != "boolean" {
		t.Errorf("extract required = %v", p)
	}
	if contains(extract["required"], "required") || contains(extract["required"], "on_fail") || contains(extract["required"], "pick") {
		t.Errorf("extract required keys = %v; required, on_fail and pick are optional", extract["required"])
	}
	wantDep := map[string]any{"anyOf": []any{
		map[string]any{"properties": map[string]any{"on_fail": map[string]any{"maxLength": 0.0}}},
		map[string]any{"required": []any{"required"}, "properties": map[string]any{"required": map[string]any{"const": true}}},
	}}
	if got := obj(obj(extract["dependentSchemas"])["on_fail"]); !reflect.DeepEqual(got, wantDep) {
		t.Errorf("extract dependentSchemas.on_fail = %v, want %v", got, wantDep)
	}
	wantPickDep := map[string]any{"anyOf": []any{
		map[string]any{"properties": map[string]any{"pick": map[string]any{"maxLength": 0.0}}},
		map[string]any{"properties": map[string]any{"type": map[string]any{"enum": []any{"json", "regex", "html"}}}},
	}}
	if got := obj(obj(extract["dependentSchemas"])["pick"]); !reflect.DeepEqual(got, wantPickDep) {
		t.Errorf("extract dependentSchemas.pick = %v, want %v", got, wantPickDep)
	}
	steps := obj(obj(defs["Step"])["properties"])
	if items := obj(obj(steps["checks"])["items"]); items["$ref"] != "#/$defs/Check" {
		t.Errorf("step checks items = %v", items)
	}
}

func contains(list any, s string) bool {
	l, _ := list.([]any)
	for _, v := range l {
		if v == s {
			return true
		}
	}
	return false
}
