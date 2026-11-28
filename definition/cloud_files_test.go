package definition_test

import (
	"bytes"
	"reflect"
	"strconv"
	"strings"
	"testing"

	validator "github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/volt-test/contract/definition"
)

// The messages of the file predicates, as a caller sees them.
const (
	unuploadedFile = "has not been uploaded; upload the test's files before dispatching the run"
	missingFile    = "has no uploaded file; upload it before the run"
	clientFileURL  = "is set by VoltTest when a run is dispatched; remove it from the definition"
)

// fileParityDoc exercises every CloudProblems refusal at once: tls paths,
// body_base64, a file by content_base64, a file by path (one of them inside
// a step group), run_once and teardown. The path values are sentinels: no
// problem may echo them.
const (
	sentinelPath      = "fixtures/SENTINELPATHVALUE.pdf"
	sentinelGroupPath = "fixtures/SENTINELGROUPVALUE.pdf"
)

func fileParityDoc() []byte {
	return []byte(`{"schema_version": "2.0", "name": "t", "virtual_users": 1, "duration": "1s",
		"tls": {"client_cert": "c.pem", "client_key": "k.pem", "ca_cert": "ca.pem"},
		"scenarios": [
			{"name": "setup", "run_once": true, "steps": [{"name": "a", "request": {"method": "GET", "url": "https://x.test/s"}}]},
			{"name": "load", "steps": [
				{"name": "raw", "request": {"method": "POST", "url": "https://x.test/r", "body_base64": "AAAA"}},
				{"name": "up", "request": {"method": "POST", "url": "https://x.test/u", "body_type": "multipart",
					"files": {"inline": {"content_base64": "AAAA"}, "doc": {"path": "` + sentinelPath + `"}}}},
				{"name": "g", "repeat": {"until": "ok == 1", "max": 2}, "steps": [
					{"name": "in-group", "request": {"method": "POST", "url": "https://x.test/g", "body_type": "multipart",
						"files": {"grouped": {"path": "` + sentinelGroupPath + `"}}}}]}]},
			{"name": "cleanup", "teardown": true, "steps": [{"name": "a", "request": {"method": "GET", "url": "https://x.test/t"}}]}]}`)
}

// Exactly one refusal left CloudProblems with the uploaded-file path: a
// multipart file's path. Every other refusal keeps its path, message and
// place in the order, as v0.8.0 reported them.
func TestCloudProblemsFileParity(t *testing.T) {
	v080 := []definition.Problem{
		{Path: "tls.client_cert", Message: cloudPEMPath},
		{Path: "tls.client_key", Message: cloudPEMPath},
		{Path: "tls.ca_cert", Message: cloudPEMPath},
		{Path: "scenarios[1].steps[0].request.body_base64", Message: cloudBinary},
		{Path: "scenarios[1].steps[1].request.files.doc.path", Message: cloudBinary},
		{Path: "scenarios[1].steps[1].request.files.inline.content_base64", Message: cloudBinary},
		{Path: "scenarios[1].steps[2].steps[0].request.files.grouped.path", Message: cloudBinary},
		{Path: "scenarios[0].run_once", Message: cloudRunOnce},
		{Path: "scenarios[2].teardown", Message: cloudTeardown},
	}
	var want, gone []definition.Problem
	for _, p := range v080 {
		if strings.HasSuffix(p.Path, ".path") && p.Message == cloudBinary {
			gone = append(gone, p)
			continue
		}
		want = append(want, p)
	}
	if len(gone) != 2 {
		t.Fatalf("the parity document no longer covers the refusal that was dropped: %s", cloudProblemLines(gone))
	}
	d := mustParse(t, fileParityDoc())
	got := definition.CloudProblems(d, 3)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("CloudProblems =\n%s\nwant\n%s", cloudProblemLines(got), cloudProblemLines(want))
	}
	for _, p := range got {
		if strings.Contains(p.String(), "SENTINEL") {
			t.Errorf("problem echoes a file path value: %s", p)
		}
	}
}

// A read set over the files cannot be written, so no reader declares one:
// files is v2-only, and a v2-only field never has a v1 type problem.
func TestReadSetRejectsFiles(t *testing.T) {
	const p = "scenarios[].steps[].request.files"
	_, err := definition.NewReadSet(p)
	if err == nil {
		t.Fatalf("NewReadSet(%q) = nil error, want one", p)
	}
	if want := `"files" is a v2-only field and never has a v1 type problem`; !strings.Contains(err.Error(), want) {
		t.Errorf("NewReadSet(%q) = %v, want it to say %s", p, err, want)
	}
}

// multipartFileStep is a step that sends one file by path.
func multipartFileStep(name, path string) string {
	return `{"name": "` + name + `", "request": {"method": "POST", "url": "/u", "body_type": "multipart",
		"files": {"doc": {"path": "` + path + `"}}}}`
}

// filePartsDoc is a definition with n file-part occurrences, one per step.
// With distinct false every step sends the same path.
func filePartsDoc(n int, distinct bool) []byte {
	steps := make([]string, 0, n)
	for i := range n {
		path := "f.bin"
		if distinct {
			path = "f" + strconv.Itoa(i) + ".bin"
		}
		steps = append(steps, multipartFileStep("s"+strconv.Itoa(i), path))
	}
	return cloudStepsDoc(`{"base_url": "https://api.test"}`, strings.Join(steps, ","))
}

// The cap counts file-part occurrences, not distinct paths: one path sent by
// eleven steps costs eleven download URLs at dispatch. The problem comes
// once, at the entry that crossed the cap, and names the count and the cap
// without echoing a path.
func TestCloudProblemsFilePartsCap(t *testing.T) {
	const cap10 = definition.MaxCloudFileParts
	if cap10 != 10 {
		t.Fatalf("MaxCloudFileParts = %d; this test is written for 10", cap10)
	}
	for _, distinct := range []bool{true, false} {
		for _, n := range []int{1, cap10} {
			d := mustParse(t, filePartsDoc(n, distinct))
			if got := definition.CloudProblems(d, 1); got != nil {
				t.Errorf("%d parts (distinct=%v): CloudProblems =\n%s\nwant nil", n, distinct, cloudProblemLines(got))
			}
		}
		d := mustParse(t, filePartsDoc(cap10+1, distinct))
		want := []definition.Problem{{
			Path: "scenarios[0].steps[10].request.files.doc",
			Message: "is one of 11 multipart file parts in the definition; VoltTest Cloud takes at most 10, " +
				"counting every step that sends a file",
		}}
		got := definition.CloudProblems(d, 1)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%d parts (distinct=%v): CloudProblems =\n%s\nwant\n%s",
				cap10+1, distinct, cloudProblemLines(got), cloudProblemLines(want))
		}
		for _, p := range got {
			if strings.Contains(p.Message, ".bin") {
				t.Errorf("the problem echoes a file path value: %s", p)
			}
		}
		if paths, wantN := definition.FilePaths(d), cap10+1; distinct && len(paths) != wantN {
			t.Errorf("FilePaths = %q, want %d", paths, wantN)
		} else if !distinct && !reflect.DeepEqual(paths, []string{"f.bin"}) {
			// The same path in eleven steps: one path, eleven parts.
			t.Errorf("FilePaths = %q, want one path", paths)
		}
	}
	// Every files entry counts, inline content included: the entries of one
	// step are counted in field-name order.
	var files, inline []string
	for i := range cap10 + 1 {
		name := "f" + strconv.Itoa(10+i)
		files = append(files, `"`+name+`": {"content_base64": "AAAA"}`)
		inline = append(inline, "scenarios[0].steps[0].request.files."+name+".content_base64")
	}
	want := make([]definition.Problem, 0, len(inline)+1)
	for _, path := range inline {
		want = append(want, definition.Problem{Path: path, Message: cloudBinary})
	}
	want = append(want, definition.Problem{
		Path: "scenarios[0].steps[0].request.files.f20",
		Message: "is one of 11 multipart file parts in the definition; VoltTest Cloud takes at most 10, " +
			"counting every step that sends a file",
	})
	wantCloudProblems(t, cloudStepsDoc(`{"base_url": "https://api.test"}`,
		`{"name": "a", "request": {"method": "POST", "url": "/a", "body_type": "multipart",
			"files": {`+strings.Join(files, ",")+`}}}`), 1, want)

	// A definition over the cap keeps every other refusal, with the cap
	// problem after the per-step ones and before run_once and teardown.
	many := make([]string, 0, cap10+1)
	for i := range cap10 + 1 {
		many = append(many, multipartFileStep("s"+strconv.Itoa(i), "f.bin"))
	}
	data := []byte(`{"schema_version": "2.0", "name": "t", "virtual_users": 1, "duration": "1s",
		"target": {"base_url": "https://api.test"},
		"scenarios": [{"name": "load", "steps": [` + strings.Join(many, ",") + `,
			{"name": "raw", "request": {"method": "POST", "url": "https://x.test/r", "body_base64": "AAAA"}}]},
			{"name": "cleanup", "teardown": true, "steps": [{"name": "a", "request": {"method": "GET", "url": "https://x.test/t"}}]}]}`)
	wantCloudProblems(t, data, 1, []definition.Problem{
		{Path: "scenarios[0].steps[11].request.body_base64", Message: cloudBinary},
		{Path: "scenarios[0].steps[10].request.files.doc", Message: "is one of 11 multipart file parts in the definition; " +
			"VoltTest Cloud takes at most 10, counting every step that sends a file"},
		{Path: "scenarios[1].teardown", Message: cloudTeardown},
	})
}

// filesDoc is a v2 definition whose one scenario sends files from a plain
// step and from a step inside a step group.
func filesDoc(stepFiles, groupFiles string) []byte {
	return []byte(`{"schema_version": "2.0", "name": "t", "virtual_users": 1, "duration": "1s",
		"scenarios": [{"name": "load", "steps": [
			{"name": "up", "request": {"method": "POST", "url": "https://x.test/u", "body_type": "multipart",
				"files": ` + stepFiles + `}},
			{"name": "g", "repeat": {"until": "ok == 1", "max": 2}, "steps": [
				{"name": "in-group", "request": {"method": "POST", "url": "https://x.test/g", "body_type": "multipart",
					"files": ` + groupFiles + `}}]}]}]}`)
}

// mixedFilesDoc sends, from the plain step, a file with a download_url, a
// file with a path alone and a file by content_base64, and from the grouped
// step one file with a path alone.
func mixedFilesDoc() []byte {
	return filesDoc(`{"done": {"path": "`+sentinelPath+`", "download_url": "https://s3.test/SENTINELURLVALUE?sig=x"},
			"a b": {"path": "shared.bin"}, "inline": {"content_base64": "AAAA"}}`,
		`{"grouped": {"path": "shared.bin"}}`)
}

// A file with a path and no download_url has not been uploaded, and is
// reported at its path, by field name, with a grouped step at its own path.
// A file the backend has given a download_url, and one sent inline, are not
// reported. No message echoes a path or a URL.
func TestUnuploadedFileProblems(t *testing.T) {
	d := mustParse(t, mixedFilesDoc())
	want := []definition.Problem{
		{Path: `scenarios[0].steps[0].request.files["a b"].path`, Message: unuploadedFile},
		{Path: "scenarios[0].steps[1].steps[0].request.files.grouped.path", Message: unuploadedFile},
	}
	got := definition.UnuploadedFileProblems(d)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("UnuploadedFileProblems =\n%s\nwant\n%s", cloudProblemLines(got), cloudProblemLines(want))
	}
	for _, p := range got {
		if strings.Contains(p.String(), "SENTINEL") || strings.Contains(p.Message, "shared.bin") ||
			strings.Contains(p.Message, "http") {
			t.Errorf("the problem echoes a path or a URL: %s", p)
		}
	}
	// Every file uploaded: nothing to report.
	if got := definition.UnuploadedFileProblems(mustParse(t, filesDoc(
		`{"doc": {"path": "a.bin", "download_url": "https://s3.test/a?sig=x"}}`,
		`{"doc": {"path": "b.bin", "download_url": "https://s3.test/b?sig=x"}}`))); got != nil {
		t.Errorf("UnuploadedFileProblems =\n%s\nwant nil", cloudProblemLines(got))
	}
	for _, d := range nonV2WithFiles(t) {
		if got := definition.UnuploadedFileProblems(d); got != nil {
			t.Errorf("UnuploadedFileProblems(v1) =\n%s\nwant nil", cloudProblemLines(got))
		}
	}
}

// A download_url in a submitted definition is reported at its own path, by
// field name, wherever the file sits: a file inside a step group is found
// without the caller walking the group, and a file sent inline is reported
// too, since Parse takes a download_url beside content_base64. The URL is
// never repeated.
func TestClientFileURLProblems(t *testing.T) {
	const imds = "http://169.254.169.254/latest/meta-data/iam/security-credentials/"
	d := mustParse(t, filesDoc(
		`{"shadow": {"path": "a.bin", "download_url": "file:///etc/shadow"},
			"inline": {"content_base64": "AAAA", "download_url": "/etc/passwd"},
			"clean": {"path": "b.bin"}}`,
		`{"imds": {"path": "c.bin", "download_url": "`+imds+`"}}`))
	want := []definition.Problem{
		{Path: "scenarios[0].steps[0].request.files.inline.download_url", Message: clientFileURL},
		{Path: "scenarios[0].steps[0].request.files.shadow.download_url", Message: clientFileURL},
		{Path: "scenarios[0].steps[1].steps[0].request.files.imds.download_url", Message: clientFileURL},
	}
	got := definition.ClientFileURLProblems(d)
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ClientFileURLProblems =\n%s\nwant\n%s", cloudProblemLines(got), cloudProblemLines(want))
	}
	for _, p := range got {
		for _, v := range []string{"etc", "169.254", "file:", "http"} {
			if strings.Contains(p.Message, v) {
				t.Errorf("the problem echoes the URL value (%s): %s", v, p)
			}
		}
	}
	// A definition with no download_url anywhere, the state a submitted one
	// has to be in. CloudProblems says nothing about these files either.
	paths := mustParse(t, filesDoc(`{"doc": {"path": "a.bin"}}`, `{"doc": {"path": "b.bin"}}`))
	if got := definition.ClientFileURLProblems(paths); got != nil {
		t.Errorf("ClientFileURLProblems =\n%s\nwant nil", cloudProblemLines(got))
	}
	// On the definition a run is dispatched with, where the backend has set
	// every file's URL, every file is reported and UnuploadedFileProblems
	// reports none: neither predicate can tell whose URL it is, so the
	// client check belongs where a user's definition arrives.
	dispatched := mustParse(t, filesDoc(
		`{"doc": {"path": "a.bin", "download_url": "https://s3.test/a?sig=x"}}`,
		`{"doc": {"path": "b.bin", "download_url": "https://s3.test/b?sig=x"}}`))
	wantDispatched := []definition.Problem{
		{Path: "scenarios[0].steps[0].request.files.doc.download_url", Message: clientFileURL},
		{Path: "scenarios[0].steps[1].steps[0].request.files.doc.download_url", Message: clientFileURL},
	}
	if got := definition.ClientFileURLProblems(dispatched); !reflect.DeepEqual(got, wantDispatched) {
		t.Errorf("ClientFileURLProblems on a dispatched definition =\n%s\nwant\n%s",
			cloudProblemLines(got), cloudProblemLines(wantDispatched))
	}
	if got := definition.UnuploadedFileProblems(dispatched); got != nil {
		t.Errorf("UnuploadedFileProblems on a dispatched definition =\n%s\nwant nil", cloudProblemLines(got))
	}
	// A v1 definition says nothing, a URL on one of its files included.
	v1 := &definition.Definition{Scenarios: []definition.Scenario{{Steps: []definition.Step{
		{Request: definition.Request{Files: map[string]definition.FilePart{
			"doc": {Path: "a.bin", DownloadURL: "file:///etc/shadow"}}}},
	}}}}
	if !v1.IsV1() {
		t.Fatal("a definition without a schema_version is not v1")
	}
	for _, d := range append(nonV2WithFiles(t), v1) {
		if got := definition.ClientFileURLProblems(d); got != nil {
			t.Errorf("ClientFileURLProblems(v1) =\n%s\nwant nil", cloudProblemLines(got))
		}
	}
}

// have is keyed on the definition path, the way MissingEnvProblems' have is
// keyed on env names: every file is reported for a nil have, and a path
// sent by two steps is reported once per step until its entry is true.
func TestMissingFileProblems(t *testing.T) {
	d := mustParse(t, mixedFilesDoc())
	const (
		done    = "scenarios[0].steps[0].request.files.done.path"
		shared  = `scenarios[0].steps[0].request.files["a b"].path`
		grouped = "scenarios[0].steps[1].steps[0].request.files.grouped.path"
	)
	// Files come by sorted field name, so "a b" before "done".
	all := []definition.Problem{
		{Path: shared, Message: missingFile},
		{Path: done, Message: missingFile},
		{Path: grouped, Message: missingFile},
	}
	for _, tc := range []struct {
		name string
		have map[string]bool
		want []definition.Problem
	}{
		{"nil", nil, all},
		{"empty", map[string]bool{}, all},
		{"false is no file", map[string]bool{sentinelPath: false, "shared.bin": false}, all},
		{"another path", map[string]bool{"other.bin": true}, all},
		{"one path covers both its steps", map[string]bool{"shared.bin": true}, all[1:2]},
		{"the download URL is not a key", map[string]bool{"https://s3.test/SENTINELURLVALUE?sig=x": true}, all},
		{"every path uploaded", map[string]bool{sentinelPath: true, "shared.bin": true}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := definition.MissingFileProblems(d, tc.have); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("MissingFileProblems =\n%s\nwant\n%s", cloudProblemLines(got), cloudProblemLines(tc.want))
			}
		})
	}
	// FilePaths lists exactly the keys a caller has to hold.
	have := map[string]bool{}
	for _, p := range definition.FilePaths(d) {
		have[p] = true
	}
	if got := definition.MissingFileProblems(d, have); got != nil {
		t.Errorf("MissingFileProblems with FilePaths uploaded =\n%s\nwant nil", cloudProblemLines(got))
	}
	for _, p := range definition.MissingFileProblems(d, nil) {
		if strings.Contains(p.Message, "SENTINEL") || strings.Contains(p.Message, "shared.bin") {
			t.Errorf("the problem echoes a path value: %s", p)
		}
	}
	for _, d := range nonV2WithFiles(t) {
		if got := definition.MissingFileProblems(d, nil); got != nil {
			t.Errorf("MissingFileProblems(v1) =\n%s\nwant nil", cloudProblemLines(got))
		}
	}
}

// FilePaths returns the distinct paths, sorted, and nothing for a
// definition that sends no file by path.
func TestFilePaths(t *testing.T) {
	d := mustParse(t, filesDoc(`{"b": {"path": "b.bin"}, "a": {"path": "z.bin"}, "i": {"content_base64": "AAAA"}}`,
		`{"g": {"path": "b.bin"}, "h": {"path": "a.bin"}}`))
	if got, want := definition.FilePaths(d), []string{"a.bin", "b.bin", "z.bin"}; !reflect.DeepEqual(got, want) {
		t.Errorf("FilePaths = %q, want %q", got, want)
	}
	noFiles := mustParse(t, cloudStepsDoc(`{"base_url": "https://api.test"}`,
		`{"name": "a", "request": {"method": "POST", "url": "/a", "body_type": "multipart", "fields": {"t": "1"}}}`))
	if got := definition.FilePaths(noFiles); got != nil {
		t.Errorf("FilePaths = %q, want nil", got)
	}
	for _, d := range nonV2WithFiles(t) {
		if got := definition.FilePaths(d); got != nil {
			t.Errorf("FilePaths(v1) = %q, want nil", got)
		}
	}
}

// nonV2WithFiles returns the definitions the file walkers say nothing
// about: a nil one, a parsed v1 document (which drops files unread) and a
// hand-built v1 definition that does carry a file.
func nonV2WithFiles(t *testing.T) []*definition.Definition {
	t.Helper()
	v1 := mustParse(t, []byte(`{"name": "t", "virtual_users": 1, "duration": "1s",
		"scenarios": [{"name": "s", "steps": [{"name": "a", "request": {"method": "POST", "url": "https://x.test/u",
			"body_type": "multipart", "files": {"doc": {"path": "a.bin"}}}}]}]}`))
	if !v1.IsV1() {
		t.Fatal("the v1 document did not parse as v1")
	}
	built := &definition.Definition{Scenarios: []definition.Scenario{{Steps: []definition.Step{
		{Request: definition.Request{Files: map[string]definition.FilePart{"doc": {Path: "a.bin"}}}},
	}}}}
	if !built.IsV1() {
		t.Fatal("a definition without a schema_version is not v1")
	}
	return []*definition.Definition{nil, v1, built}
}

// download_url is dispatch-only: the v2 parser accepts it on a file, and
// the published schema has no such key, so a document carrying one is not
// schema-valid.
func TestV2FileDownloadURLAccepted(t *testing.T) {
	data := filesDoc(`{"doc": {"path": "report.pdf", "download_url": "https://s3.test/report.pdf?sig=x"}}`,
		`{"doc": {"path": "b.bin", "download_url": "https://s3.test/b.bin?sig=x"}}`)
	d := mustParse(t, data)
	f := d.Scenarios[0].Steps[0].Request.Files["doc"]
	if f.Path != "report.pdf" || f.DownloadURL != "https://s3.test/report.pdf?sig=x" {
		t.Errorf("FilePart = %+v", f)
	}
	inst, err := validator.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	if err := compileSchema(t).Validate(inst); err == nil {
		t.Error("the published schema accepts download_url; it must stay out of the schema")
	}
}

// The file limits are contract values: a consumer may read them, and
// changing one is a contract change, not a setting.
func TestCloudFileLimits(t *testing.T) {
	for _, tc := range []struct {
		name string
		got  int
		want int
	}{
		{"MaxCloudFileBytes", definition.MaxCloudFileBytes, 5 << 20},
		{"MaxCloudFilesTotalBytes", definition.MaxCloudFilesTotalBytes, 20 << 20},
		{"MaxCloudFileParts", definition.MaxCloudFileParts, 10},
	} {
		if tc.got != tc.want {
			t.Errorf("%s = %d, want %d", tc.name, tc.got, tc.want)
		}
	}
}
