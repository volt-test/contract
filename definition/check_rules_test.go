package definition_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"sort"
	"testing"

	validator "github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/volt-test/contract/definition"
)

// committedCheck returns $defs.Check from the committed schema file.
func committedCheck(t *testing.T) map[string]any {
	t.Helper()
	var s map[string]any
	if err := json.Unmarshal(readFile(t, schemaPath), &s); err != nil {
		t.Fatal(err)
	}
	check, _ := s["$defs"].(map[string]any)["Check"].(map[string]any)
	if check == nil {
		t.Fatal("schema has no $defs.Check")
	}
	return check
}

// operatorKinds maps each operator key of the committed Check schema to
// the kind of value it holds: list, text, flag or scalar.
func operatorKinds(t *testing.T, check map[string]any) map[string]string {
	t.Helper()
	kinds := map[string]string{}
	for k, v := range check["properties"].(map[string]any) {
		switch k {
		case "name", "type", "selector", "on_fail":
			continue
		}
		switch p := v.(map[string]any); {
		case p["type"] == "array":
			kinds[k] = "list"
		case p["type"] == "boolean":
			kinds[k] = "flag"
		case p["type"] == "string":
			kinds[k] = "text"
		case p["type"] == nil && p["anyOf"] != nil:
			kinds[k] = "scalar"
		default:
			t.Fatalf("check %s = %v: unknown operator kind", k, p)
		}
	}
	return kinds
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// TestCheckRulesPublished decodes the per-type rules from the committed
// schema's $defs.Check.allOf and compares them with Parse's rules and
// FailMode defaults. Only the forms the generator writes are accepted.
func TestCheckRulesPublished(t *testing.T) {
	check := committedCheck(t)
	kinds := operatorKinds(t, check)
	rules := definition.CheckRulesForTest()
	enum := map[string]bool{}
	for _, v := range check["properties"].(map[string]any)["type"].(map[string]any)["enum"].([]any) {
		enum[v.(string)] = true
	}
	refuses := map[string]any{
		"list":   map[string]any{"maxItems": 0.0},
		"text":   map[string]any{"maxLength": 0.0},
		"flag":   false,
		"scalar": false,
	}

	seen := map[string]bool{}
	for i, b := range check["allOf"].([]any) {
		branch := b.(map[string]any)
		cond, _ := branch["if"].(map[string]any)
		typ, _ := cond["properties"].(map[string]any)["type"].(map[string]any)["const"].(string)
		if !enum[typ] {
			t.Errorf("allOf[%d] is for %q, not a check type", i, typ)
			continue
		}
		if seen[typ] {
			t.Errorf("allOf[%d]: a second branch for %s", i, typ)
			continue
		}
		seen[typ] = true
		then, _ := branch["then"].(map[string]any)
		for k := range then {
			if k != "properties" && k != "required" {
				t.Errorf("%s: then has %s", typ, k)
			}
		}
		props, _ := then["properties"].(map[string]any)

		var got definition.CheckRuleForTest
		switch sel := props["selector"]; {
		case reflect.DeepEqual(sel, map[string]any{"maxLength": 0.0}) && then["required"] == nil:
		case reflect.DeepEqual(then["required"], []any{"selector"}):
			s, _ := sel.(map[string]any)
			phrase, _ := s["description"].(string)
			if len(s) != 2 || s["minLength"] != 1.0 || phrase == "" {
				t.Errorf("%s: selector = %v, want {minLength: 1, description}", typ, sel)
			}
			got.Selector = phrase
		default:
			t.Errorf("%s: selector = %v, required = %v", typ, sel, then["required"])
		}
		var narrowed []string
		for _, k := range sortedKeys(kinds) {
			v, set := props[k]
			switch {
			case !set:
				got.Ops = append(got.Ops, k)
			case reflect.DeepEqual(v, refuses[kinds[k]]):
			case kinds[k] == "scalar" && reflect.DeepEqual(v, map[string]any{"type": "string"}):
				got.Ops = append(got.Ops, k)
				narrowed = append(narrowed, k)
			case k == "contains" && reflect.DeepEqual(v, map[string]any{"type": "string", "minLength": 1.0}):
				got.Ops = append(got.Ops, k)
				narrowed = append(narrowed, k)
				got.NoEmptyContains = true
			default:
				t.Errorf("%s: %s = %v, not a form the generator writes", typ, k, v)
			}
		}
		// String values narrow equals and contains together.
		var scalars []string
		for _, k := range got.Ops {
			if kinds[k] == "scalar" {
				scalars = append(scalars, k)
			}
		}
		if len(narrowed) > 0 && !slices.Equal(narrowed, scalars) {
			t.Errorf("%s: narrows %q of %q to strings", typ, narrowed, scalars)
		}
		got.StringValue = len(narrowed) > 0
		for k := range props {
			if _, op := kinds[k]; !op && k != "selector" && k != "on_fail" {
				t.Errorf("%s: then names %s, not a check key", typ, k)
			}
		}

		ct := definition.CheckType(typ)
		want, ok := rules[ct]
		if !ok {
			t.Errorf("%s: no Parse rule", typ)
			continue
		}
		want.Ops = slices.Clone(want.Ops)
		sort.Strings(want.Ops)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: schema publishes %+v, Parse applies %+v", typ, got, want)
		}
		wantDefault := map[string]any{"default": string(definition.Check{Type: ct}.FailMode())}
		if !reflect.DeepEqual(props["on_fail"], wantDefault) {
			t.Errorf("%s: on_fail = %v, want %v", typ, props["on_fail"], wantDefault)
		}
	}
	for _, name := range definition.CheckTypesForTest {
		if !seen[name] {
			t.Errorf("no branch for check type %s", name)
		}
	}
}

// checkGrid holds the compiled schema and judges check documents by Parse and
// the schema together.
type checkGrid struct {
	schema *validator.Schema
}

// judge returns whether Parse and the schema accept doc, failing when
// Parse accepts what the schema rejects or rejects with anything but a
// *ValidationError.
func (g checkGrid) judge(t *testing.T, doc []byte) (parse, schema bool) {
	t.Helper()
	_, err := definition.Parse(doc)
	var ve *definition.ValidationError
	if err != nil && !errors.As(err, &ve) {
		t.Fatalf("Parse error = %v, want *ValidationError\n%s", err, doc)
	}
	schemaErr := validateAgainstSchema(t, g.schema, doc)
	if err == nil && schemaErr != nil {
		t.Errorf("schema rejects a definition Parse accepts: %v\n%s", schemaErr, doc)
	}
	return err == nil, schemaErr == nil
}

// both checks that Parse and the schema both accept (or both reject) the
// document with check c.
func (g checkGrid) both(t *testing.T, c map[string]any, accept bool) {
	t.Helper()
	doc := withChecks(t, c)
	parse, schema := g.judge(t, doc)
	if parse != accept || schema != accept {
		t.Errorf("Parse accepts: %v, schema accepts: %v, want %v for both\n%s", parse, schema, accept, doc)
	}
}

// TestCheckRulesSchemaAgreesWithParse runs checks of every type through
// Parse and the schema: the per-type branches must never reject what
// Parse accepts, and must reject what they publish as refused.
func TestCheckRulesSchemaAgreesWithParse(t *testing.T) {
	g := checkGrid{schema: compileSchema(t)}
	kinds := operatorKinds(t, committedCheck(t))
	rules := definition.CheckRulesForTest()
	samples := map[string]any{
		"in": []any{200}, "not_in": []any{500}, "between": []any{200, 299},
		"equals": "x", "contains": "x", "not_contains": "x", "matches": "a",
		"exists": true, "missing": true, "empty": true,
		"is": "array", "count": "> 0", "size": "< 50kb", "duration": "< 500ms", "expr": "status == 200",
	}
	selectors := map[definition.CheckType]string{
		definition.CheckHeader: "X-A", definition.CheckJSON: "$.a", definition.CheckHTML: "h1", definition.CheckCookie: "s",
	}
	if got, want := sortedKeys(samples), sortedKeys(kinds); !reflect.DeepEqual(got, want) {
		t.Fatalf("sample operators %q, schema operators %q", got, want)
	}
	for ct, r := range rules {
		if _, ok := selectors[ct]; ok != (r.Selector != "") {
			t.Fatalf("sample selector for %s: %v, takes a selector: %v", ct, ok, r.Selector != "")
		}
	}
	ops := sortedKeys(kinds)
	// check returns a check of type ct with its sample selector, assert's
	// name and the key-value pairs kv.
	check := func(ct definition.CheckType, kv ...any) map[string]any {
		c := map[string]any{"type": string(ct)}
		if sel, ok := selectors[ct]; ok {
			c["selector"] = sel
		}
		if ct == definition.CheckAssert {
			c["name"] = "n"
		}
		for i := 0; i < len(kv); i += 2 {
			c[kv[i].(string)] = kv[i+1]
		}
		return c
	}
	base := func(ct definition.CheckType, kv ...any) map[string]any {
		op := rules[ct].Ops[0]
		return check(ct, append([]any{op, samples[op]}, kv...)...)
	}

	for _, name := range definition.CheckTypesForTest {
		ct := definition.CheckType(name)
		r := rules[ct]
		t.Run(name, func(t *testing.T) {
			t.Run("operators", func(t *testing.T) {
				for _, k := range ops {
					g.both(t, check(ct, k, samples[k]), slices.Contains(r.Ops, k))
				}
			})
			t.Run("zero values", func(t *testing.T) {
				for _, k := range ops {
					g.both(t, base(ct, k, nil), false)
					if k == r.Ops[0] {
						continue
					}
					takes := slices.Contains(r.Ops, k)
					switch kinds[k] {
					case "list":
						g.both(t, base(ct, k, []any{}), true)
					case "text":
						g.both(t, base(ct, k, ""), true)
					case "scalar":
						if !takes {
							for _, v := range []any{"", 0, false} {
								g.both(t, base(ct, k, v), false)
							}
						}
					case "flag":
						if !takes {
							g.both(t, base(ct, k, false), false)
						}
					}
				}
			})
			t.Run("kinds", func(t *testing.T) {
				for _, k := range []string{"equals", "contains"} {
					if !slices.Contains(r.Ops, k) {
						continue
					}
					for _, v := range []any{"x", "", 0, 1.5, true, false} {
						s, isString := v.(string)
						accept := (isString && !(k == "contains" && r.NoEmptyContains && s == "")) ||
							(!r.StringValue && !isString)
						g.both(t, check(ct, k, v), accept)
					}
					for _, v := range []any{nil, map[string]any{}, []any{}} {
						g.both(t, check(ct, k, v), false)
					}
				}
			})
			t.Run("selectors", func(t *testing.T) {
				withSelector := func(sel any) map[string]any {
					c := base(ct)
					delete(c, "selector")
					if sel != nil {
						c["selector"] = sel
					}
					return c
				}
				if r.Selector == "" {
					g.both(t, withSelector(nil), true)
					g.both(t, withSelector(""), true)
					g.both(t, withSelector("h1"), false)
					g.both(t, withSelector(" "), false)
					return
				}
				g.both(t, withSelector(nil), false)
				g.both(t, withSelector(""), false)
				g.both(t, withSelector(selectors[ct]), true)
				// The one allowed disagreement: Parse trims white space.
				for _, blank := range []string{" ", "\t", "\u00a0"} {
					doc := withChecks(t, withSelector(blank))
					if parse, schema := g.judge(t, doc); parse || !schema {
						t.Errorf("selector %q: Parse accepts: %v, schema accepts: %v; want Parse alone to reject", blank, parse, schema)
					}
				}
			})
		})
	}

	// A duplicate key reads as its last copy in both Parse and the
	// schema, and a case variant of type is an unknown key in v2.
	t.Run("duplicate type", func(t *testing.T) {
		placeholder := []byte(`{"type":"__X__"}`)
		splice := func(t *testing.T, check string) []byte {
			doc := withChecks(t, map[string]any{"type": "__X__"})
			if n := bytes.Count(doc, placeholder); n != 1 {
				t.Fatalf("placeholder appears %d times in %s", n, doc)
			}
			return bytes.Replace(doc, placeholder, []byte(check), 1)
		}
		for _, tc := range []struct {
			check   string
			accept  bool
			unknown bool
		}{
			{check: `{"type":"header","type":"status","in":[200]}`, accept: true},
			{check: `{"type":"status","type":"header","in":[200]}`},
			{check: `{"Type":"status","type":"status","in":[200]}`, unknown: true},
		} {
			t.Run(tc.check, func(t *testing.T) {
				doc := splice(t, tc.check)
				_, err := definition.Parse(doc)
				var ve *definition.ValidationError
				var ufe *definition.UnknownFieldError
				switch {
				case tc.accept && err != nil:
					t.Errorf("Parse: %v", err)
				case !tc.accept && tc.unknown && !errors.As(err, &ufe):
					t.Errorf("Parse error = %v, want *UnknownFieldError", err)
				case !tc.accept && !tc.unknown && !errors.As(err, &ve):
					t.Errorf("Parse error = %v, want *ValidationError", err)
				}
				schemaErr := validateAgainstSchema(t, g.schema, doc)
				if (schemaErr == nil) != tc.accept {
					t.Errorf("schema error = %v, want accept: %v\n%s", schemaErr, tc.accept, doc)
				}
			})
		}
	})
}
