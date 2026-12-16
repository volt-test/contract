package schema_test

import (
	"bytes"
	"encoding/json"
	"reflect"
	"sort"
	"strings"
	"testing"

	validator "github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/volt-test/contract/schema"
)

const (
	draft    = "https://json-schema.org/draft/2020-12/schema"
	idPrefix = "https://raw.githubusercontent.com/volt-test/contract/main/schema/"
	defsRef  = "#/$defs/"
)

// allowedKeywords is the closed set of keywords the schemas may use, so a
// reader with a minimal validator can still check every document.
var allowedKeywords = map[string]bool{
	"$schema": true, "$id": true, "$defs": true, "title": true, "description": true,
	"format": true, "contentEncoding": true, "$ref": true, "type": true,
	"properties": true, "required": true, "additionalProperties": true,
	"items": true, "enum": true, "minimum": true,
}

type schemaFile struct {
	name string
	data func() []byte
}

var files = []schemaFile{
	{"result.schema.json", schema.Result},
	{"progress.schema.json", schema.Progress},
}

func decode(t *testing.T, f schemaFile) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(f.data(), &doc); err != nil {
		t.Fatalf("%s: %v", f.name, err)
	}
	return doc
}

// visit calls fn for sub and every subschema reachable from it through $defs,
// properties and items, with a JSON-pointer-like path.
func visit(t *testing.T, name, path string, sub any, fn func(path string, s map[string]any)) {
	t.Helper()
	s, ok := sub.(map[string]any)
	if !ok {
		t.Errorf("%s%s: subschema is %T, want an object", name, path, sub)
		return
	}
	fn(path, s)
	for _, kw := range []string{"$defs", "properties"} {
		v, ok := s[kw]
		if !ok {
			continue
		}
		m, ok := v.(map[string]any)
		if !ok {
			t.Errorf("%s%s/%s is %T, want an object", name, path, kw, v)
			continue
		}
		for _, k := range sortedKeys(m) {
			visit(t, name, path+"/"+kw+"/"+k, m[k], fn)
		}
	}
	if v, ok := s["items"]; ok {
		visit(t, name, path+"/items", v, fn)
	}
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func TestSchemas(t *testing.T) {
	t.Run("header", func(t *testing.T) {
		for _, f := range files {
			doc := decode(t, f)
			if got := doc["$schema"]; got != draft {
				t.Errorf("%s: $schema = %v, want %s", f.name, got, draft)
			}
			if got, want := doc["$id"], idPrefix+f.name; got != want {
				t.Errorf("%s: $id = %v, want %s", f.name, got, want)
			}
		}
	})

	t.Run("compiles", func(t *testing.T) {
		for _, f := range files {
			doc, err := validator.UnmarshalJSON(bytes.NewReader(f.data()))
			if err != nil {
				t.Fatalf("%s: %v", f.name, err)
			}
			c := validator.NewCompiler()
			if err := c.AddResource(idPrefix+f.name, doc); err != nil {
				t.Fatalf("%s: %v", f.name, err)
			}
			if _, err := c.Compile(idPrefix + f.name); err != nil {
				t.Errorf("%s: %v", f.name, err)
			}
		}
	})

	t.Run("keywords", func(t *testing.T) {
		for _, f := range files {
			visit(t, f.name, "", decode(t, f), func(path string, s map[string]any) {
				for _, k := range sortedKeys(s) {
					if !allowedKeywords[k] {
						t.Errorf("%s%s: keyword %q is not allowed", f.name, path, k)
					}
				}
			})
		}
	})

	t.Run("open", func(t *testing.T) {
		for _, f := range files {
			visit(t, f.name, "", decode(t, f), func(path string, s map[string]any) {
				if _, ok := s["additionalProperties"]; ok {
					t.Errorf("%s%s: additionalProperties is set; the schemas stay open", f.name, path)
				}
			})
		}
	})

	t.Run("local refs", func(t *testing.T) {
		for _, f := range files {
			doc := decode(t, f)
			defs, _ := doc["$defs"].(map[string]any)
			visit(t, f.name, "", doc, func(path string, s map[string]any) {
				v, ok := s["$ref"]
				if !ok {
					return
				}
				ref, ok := v.(string)
				if !ok || !strings.HasPrefix(ref, defsRef) {
					t.Errorf("%s%s: $ref %v must start with %s", f.name, path, v, defsRef)
					return
				}
				if _, ok := defs[strings.TrimPrefix(ref, defsRef)]; !ok {
					t.Errorf("%s%s: $ref %s does not resolve in this file", f.name, path, ref)
				}
			})
		}
	})

	result, progress := decode(t, files[0]), decode(t, files[1])

	t.Run("shared threshold", func(t *testing.T) {
		r := result["$defs"].(map[string]any)["threshold"]
		p := progress["$defs"].(map[string]any)["threshold"]
		if r == nil || !reflect.DeepEqual(r, p) {
			t.Errorf("$defs.threshold differs between the two files:\nresult:   %v\nprogress: %v", r, p)
		}
	})

	t.Run("shared status", func(t *testing.T) {
		want := []any{"completed", "stopped", "failed", "aborted"}
		r := result["properties"].(map[string]any)["status"].(map[string]any)["enum"]
		p := progress["properties"].(map[string]any)["status"].(map[string]any)["enum"]
		if !reflect.DeepEqual(r, want) {
			t.Errorf("result status enum = %v, want %v", r, want)
		}
		if !reflect.DeepEqual(p, want) {
			t.Errorf("progress status enum = %v, want %v", p, want)
		}
	})
}

func TestCopies(t *testing.T) {
	for _, f := range files {
		a := f.data()
		if len(a) == 0 {
			t.Fatalf("%s: empty", f.name)
		}
		orig := a[0]
		a[0] ^= 0xff
		if b := f.data(); b[0] != orig {
			t.Errorf("%s: changing a returned copy changed the next one", f.name)
		}
	}
}
