package schema_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	validator "github.com/santhosh-tekuri/jsonschema/v6"
)

const (
	samplesDir     = "../samples"
	definitionPath = "test-definition.schema.json"
)

// sampleWant is what each recorded run must show.
var sampleWant = map[string]struct {
	status     string
	passed     bool
	hasErrors  bool
	hasAbort   bool
	eventOrder []string // event names in file order, repeats collapsed
}{
	"passed":           {status: "completed", passed: true},
	"threshold-failed": {status: "completed", hasErrors: true},
	"aborted": {status: "aborted", hasAbort: true,
		eventOrder: []string{"started", "window", "threshold_breached", "aborting", "completed"}},
	"stopped": {status: "stopped"},
}

// sampleFiles are the only files a sample directory may hold.
var sampleFiles = map[string]bool{"definition.json": true, "result.json": true, "progress.jsonl": true}

// compile compiles doc with format and content assertions on.
func compile(t *testing.T, id string, doc any) *validator.Schema {
	t.Helper()
	c := validator.NewCompiler()
	c.AssertFormat()
	c.AssertContent()
	if err := c.AddResource(id, doc); err != nil {
		t.Fatalf("%s: %v", id, err)
	}
	s, err := c.Compile(id)
	if err != nil {
		t.Fatalf("%s: %v", id, err)
	}
	return s
}

// unmarshal decodes data, failing on a duplicate object key: both decoders
// keep the last value, so a duplicate would hide a value from validation.
func unmarshal(t *testing.T, name string, data []byte) any {
	t.Helper()
	if err := noDuplicateKeys(data); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	v, err := validator.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return v
}

// noDuplicateKeys reports the first object key that appears twice in the
// same object.
func noDuplicateKeys(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var walk func() error
	walk = func() error {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		switch tok {
		case json.Delim('{'):
			seen := map[string]bool{}
			for dec.More() {
				k, err := dec.Token()
				if err != nil {
					return err
				}
				key := k.(string)
				if seen[key] {
					return fmt.Errorf("duplicate key %q", key)
				}
				seen[key] = true
				if err := walk(); err != nil {
					return err
				}
			}
			_, err = dec.Token()
			return err
		case json.Delim('['):
			for dec.More() {
				if err := walk(); err != nil {
					return err
				}
			}
			_, err = dec.Token()
			return err
		}
		return nil
	}
	return walk()
}

// openAndClosed returns the schema as published, and a copy with
// additionalProperties false on every object schema that lists properties,
// so a sample holding a property the schema does not describe fails.
func openAndClosed(t *testing.T, f schemaFile) (open, closed *validator.Schema) {
	t.Helper()
	open = compile(t, idPrefix+f.name, unmarshal(t, f.name, f.data()))
	doc := unmarshal(t, f.name, f.data())
	visit(t, f.name, "", doc, func(_ string, s map[string]any) {
		if _, ok := s["properties"]; ok {
			s["additionalProperties"] = false
		}
	})
	closed = compile(t, idPrefix+"closed/"+f.name, doc)
	return open, closed
}

// jsonlLines splits a progress stream into lines; one trailing newline is
// allowed, any other empty line is an error.
func jsonlLines(t *testing.T, name string, data []byte) [][]byte {
	t.Helper()
	if len(data) == 0 {
		t.Fatalf("%s: empty file", name)
	}
	lines := bytes.Split(bytes.TrimSuffix(data, []byte("\n")), []byte("\n"))
	for i, l := range lines {
		if len(bytes.TrimSpace(l)) == 0 {
			t.Fatalf("%s:%d: empty line", name, i+1)
		}
	}
	return lines
}

func TestSamples(t *testing.T) {
	entries, err := os.ReadDir(samplesDir)
	if err != nil {
		t.Fatal(err)
	}
	var dirs []string
	for _, e := range entries {
		if e.IsDir() {
			dirs = append(dirs, e.Name())
		}
	}
	var want []string
	for name := range sampleWant {
		want = append(want, name)
	}
	sort.Strings(want)
	if !reflect.DeepEqual(dirs, want) {
		t.Fatalf("sample directories = %v, want %v", dirs, want)
	}

	resultOpen, resultClosed := openAndClosed(t, files[0])
	progressOpen, progressClosed := openAndClosed(t, files[1])
	defData, err := os.ReadFile(definitionPath)
	if err != nil {
		t.Fatal(err)
	}
	definition := compile(t, idPrefix+definitionPath, unmarshal(t, definitionPath, defData))

	streams := 0
	for _, name := range dirs {
		dir := filepath.Join(samplesDir, name)
		w := sampleWant[name]
		t.Run(name, func(t *testing.T) {
			list, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, e := range list {
				if !sampleFiles[e.Name()] {
					t.Errorf("%s: unexpected file %s", dir, e.Name())
				}
			}

			def := filepath.Join(dir, "definition.json")
			data, err := os.ReadFile(def)
			if err != nil {
				t.Fatal(err)
			}
			if err := definition.Validate(unmarshal(t, def, data)); err != nil {
				t.Errorf("%s: %v", def, err)
			}

			res := filepath.Join(dir, "result.json")
			data, err = os.ReadFile(res)
			if err != nil {
				t.Fatal(err)
			}
			inst := unmarshal(t, res, data)
			if err := resultOpen.Validate(inst); err != nil {
				t.Errorf("%s: %v", res, err)
			}
			if err := resultClosed.Validate(inst); err != nil {
				t.Errorf("%s (closed): %v", res, err)
			}
			var doc struct {
				Status  string `json:"status"`
				Passed  bool   `json:"passed"`
				Summary struct {
					TotalRequests int64 `json:"total_requests"`
				} `json:"summary"`
				Errors      []json.RawMessage `json:"errors"`
				AbortReason json.RawMessage   `json:"abort_reason"`
			}
			if err := json.Unmarshal(data, &doc); err != nil {
				t.Fatalf("%s: %v", res, err)
			}
			if doc.Status != w.status || doc.Passed != w.passed {
				t.Errorf("%s: status %q passed %v, want %q %v", res, doc.Status, doc.Passed, w.status, w.passed)
			}
			if doc.Summary.TotalRequests <= 0 {
				t.Errorf("%s: summary.total_requests = %d, want > 0", res, doc.Summary.TotalRequests)
			}
			if w.hasErrors && len(doc.Errors) == 0 {
				t.Errorf("%s: errors is empty; this sample shows the shape of an error", res)
			}
			if hasAbort := len(doc.AbortReason) > 0 && string(doc.AbortReason) != "null"; hasAbort != w.hasAbort {
				t.Errorf("%s: abort_reason = %s, want present %v", res, doc.AbortReason, w.hasAbort)
			}

			prog := filepath.Join(dir, "progress.jsonl")
			data, err = os.ReadFile(prog)
			if os.IsNotExist(err) {
				if w.eventOrder != nil {
					t.Fatalf("%s: missing", prog)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			streams++
			var order []string
			for i, line := range jsonlLines(t, prog, data) {
				inst := unmarshal(t, prog, line)
				if err := progressOpen.Validate(inst); err != nil {
					t.Errorf("%s:%d: %v", prog, i+1, err)
				}
				if err := progressClosed.Validate(inst); err != nil {
					t.Errorf("%s:%d (closed): %v", prog, i+1, err)
				}
				var ev struct {
					Event  string `json:"event"`
					Reason string `json:"reason"`
					Status string `json:"status"`
				}
				if err := json.Unmarshal(line, &ev); err != nil {
					t.Fatalf("%s:%d: %v", prog, i+1, err)
				}
				switch {
				case ev.Event == "log":
					t.Errorf("%s:%d: a progress file holds no log events", prog, i+1)
				case ev.Event == "aborting" && w.hasAbort && ev.Reason != "threshold":
					t.Errorf("%s:%d: aborting reason %q, want threshold", prog, i+1, ev.Reason)
				case ev.Event == "completed" && ev.Status != w.status:
					t.Errorf("%s:%d: completed status %q, want %q", prog, i+1, ev.Status, w.status)
				}
				if len(order) == 0 || order[len(order)-1] != ev.Event {
					order = append(order, ev.Event)
				}
			}
			if w.eventOrder != nil && !reflect.DeepEqual(order, w.eventOrder) {
				t.Errorf("%s: events %s, want %s", prog, strings.Join(order, " "), strings.Join(w.eventOrder, " "))
			}
		})
	}
	if streams == 0 {
		t.Error("no sample has a progress.jsonl")
	}
}

func TestNoDuplicateKeys(t *testing.T) {
	tests := []struct {
		in      string
		wantErr bool
	}{
		{`{"a":1,"b":{"a":2},"c":[{"a":1},{"a":2}]}`, false},
		{`{"status":"bogus","status":"completed"}`, true},
		{`{"a":{"b":1,"b":2}}`, true},
		{`[{"a":1},{"x":[{"k":1,"k":1}]}]`, true},
		{`{"a":`, true},
	}
	for _, tt := range tests {
		if err := noDuplicateKeys([]byte(tt.in)); (err != nil) != tt.wantErr {
			t.Errorf("noDuplicateKeys(%s) = %v, want error %v", tt.in, err, tt.wantErr)
		}
	}
}
