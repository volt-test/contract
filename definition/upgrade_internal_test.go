package definition

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// TestV1DropRecorderLeavesParseUnchanged: recording dropped keys changes
// neither the Definition nor the rewritten document.
func TestV1DropRecorderLeavesParseUnchanged(t *testing.T) {
	var files []string
	err := filepath.Walk(filepath.Join("..", "testdata", "v1"), func(p string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() && filepath.Ext(p) == ".json" {
			files = append(files, p)
		}
		return err
	})
	if err != nil || len(files) == 0 {
		t.Fatalf("fixtures: %v (%d)", err, len(files))
	}
	files = append(files, filepath.Join("..", "testdata", "recorded", "v1_header_array.json"))
	recorded := 0
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		plain, plainDoc, err1 := readV1(data, false, nil)
		var drops dropRecorder
		withDrops, doc, err2 := readV1(data, false, &drops)
		if (err1 == nil) != (err2 == nil) || !reflect.DeepEqual(plain, withDrops) || string(plainDoc) != string(doc) {
			t.Errorf("%s: recording changed the result", f)
		}
		recorded += len(drops.keys)
	}
	if recorded == 0 {
		t.Fatal("no key recorded; the recorder is not wired")
	}
}

func TestV1DropRecorderPaths(t *testing.T) {
	var drops dropRecorder
	_, _, err := readV1([]byte(`{"name":"t","Bogus":1,"THRESHOLDS":[],"scenarios":[{"name":"s","steps":[{"name":"a","request":{"method":"GET","url":"u","Timeout":"1s","a.b":1}}]}]}`), false, &drops)
	if err != nil {
		t.Fatal(err)
	}
	want := []droppedKey{
		{parent: "", path: "Bogus"},
		{parent: "", path: "thresholds", v2Only: true},
		{parent: "scenarios[0].steps[0].request", path: "scenarios[0].steps[0].request.timeout", v2Only: true},
		{parent: "scenarios[0].steps[0].request", path: `scenarios[0].steps[0].request["a.b"]`},
	}
	if !reflect.DeepEqual(drops.keys, want) || drops.omitted != 0 {
		t.Errorf("drops = %+v\nwant %+v", drops, want)
	}
}

// TestUpgradeHeaderFirstValue: a header with several values keeps the
// first, the one v1 sent. Parse never gives a v1 header several values,
// so this calls the merge directly.
func TestUpgradeHeaderFirstValue(t *testing.T) {
	u := &upgrader{}
	got := u.headers("r", Request{Headers: map[string]HeaderValues{"A": {"1", "2"}, "B": {}}})
	if want := map[string]HeaderValues{"A": {"1"}, "B": {""}}; !reflect.DeepEqual(got, want) {
		t.Errorf("headers = %v, want %v", got, want)
	}
	if len(u.notes) != 1 || u.notes[0].Code != "header_first_value" || u.notes[0].Path != "r.headers.A" {
		t.Errorf("notes = %+v", u.notes)
	}
}

func TestUnescapeHTML(t *testing.T) {
	for in, want := range map[string]string{
		`{"a":"x\u0026y\u003cz\u003e"}`: `{"a":"x&y<z>"}`,
		`{"a":"\\u0026"}`:               `{"a":"\\u0026"}`,
		`{"a":"\\\u0026"}`:              `{"a":"\\&"}`,
		`{"a":"\u2028\"\u0026"}`:        `{"a":"\u2028\"&"}`,
		`{"\u0026":1}`:                  `{"&":1}`,
		`{"a":1}`:                       `{"a":1}`,
	} {
		if got := string(unescapeHTML([]byte(in))); got != want {
			t.Errorf("unescapeHTML(%s) = %s, want %s", in, got, want)
		}
	}
}

func TestInlineExpectedStatuses(t *testing.T) {
	for in, want := range map[string]string{
		"{\n  \"expected_statuses\": [\n    200,\n    201\n  ],\n  \"a\": 1\n}": "{\n  \"expected_statuses\": [200, 201],\n  \"a\": 1\n}",
		"{\n  \"a\": 1,\n  \"expected_statuses\": [\n    404\n  ]\n}":           "{\n  \"a\": 1,\n  \"expected_statuses\": [404]\n}",
		"{\n  \"expected_statuses\": []\n}":                                     "{\n  \"expected_statuses\": []\n}",
		"{\n  \"expected_statuses\": [\n    \"x\"\n  ]\n}":                      "{\n  \"expected_statuses\": [\n    \"x\"\n  ]\n}",
		"{\n  \"s\": {\n    \"expected_statuses\": [\n      200\n    ]\n  }\n}": "{\n  \"s\": {\n    \"expected_statuses\": [\n      200\n    ]\n  }\n}",
		"{\n  \"a\": \"\\n  \\\"expected_statuses\\\": [\\n    1\\n  ]\"\n}":    "{\n  \"a\": \"\\n  \\\"expected_statuses\\\": [\\n    1\\n  ]\"\n}",
	} {
		if got := string(inlineExpectedStatuses([]byte(in))); got != want {
			t.Errorf("inlineExpectedStatuses(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestInlineExpectedStatusesKeepsValue: on every v1 fixture the text is
// the encoder's 2-space indent of the same compact JSON with only the
// expected_statuses array folded onto one line, and folding again changes
// nothing.
func TestInlineExpectedStatusesKeepsValue(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("..", "testdata", "v1", "*", "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("fixtures: %v (%d)", err, len(files))
	}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		up, err := UpgradeV1(data, UpgradeOptions{})
		if err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		var compact, indented bytes.Buffer
		if err := json.Compact(&compact, up.Definition); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		if err := json.Indent(&indented, compact.Bytes(), "", "  "); err != nil {
			t.Fatal(err)
		}
		if bytes.Equal(indented.Bytes(), up.Definition) {
			t.Errorf("%s: nothing folded", f)
		}
		if got := inlineExpectedStatuses(indented.Bytes()); !bytes.Equal(got, up.Definition) {
			t.Errorf("%s: the text is not the folded indent of its own value", f)
		}
		if again := inlineExpectedStatuses(up.Definition); !bytes.Equal(again, up.Definition) {
			t.Errorf("%s: folding is not idempotent", f)
		}
		if !bytes.Contains(up.Definition, []byte("\n  \"expected_statuses\": [200, 201, ")) {
			t.Errorf("%s: expected_statuses not on one line", f)
		}
	}
}
