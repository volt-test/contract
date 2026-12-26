package definition

import (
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
		var drops []droppedKey
		withDrops, doc, err2 := readV1(data, false, &drops)
		if (err1 == nil) != (err2 == nil) || !reflect.DeepEqual(plain, withDrops) || string(plainDoc) != string(doc) {
			t.Errorf("%s: recording changed the result", f)
		}
		recorded += len(drops)
	}
	if recorded == 0 {
		t.Fatal("no key recorded; the recorder is not wired")
	}
}

func TestV1DropRecorderPaths(t *testing.T) {
	var drops []droppedKey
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
	if !reflect.DeepEqual(drops, want) {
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
