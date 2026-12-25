package definition

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
)

const (
	cloudPathMessage      = "must be inline PEM on VoltTest Cloud (a file path cannot be read on a cloud node)"
	cloudSetupMessage     = " scenarios are not supported on VoltTest Cloud yet; run them with the headless engine"
	cloudBinaryMessage    = "is not available on VoltTest Cloud yet; run this test headless"
	missingEnvMessage     = " has no value; supply it in the run's env"
	invalidEnvNameMessage = "an ${env.*} reference has an invalid name; names use letters, digits and _"
	cloudFilePartsMessage = "is one of %d multipart file parts in the definition; VoltTest Cloud takes at most %d, " +
		"counting every step that sends a file"
	unuploadedFileMessage = "has not been uploaded; upload the test's files before dispatching the run"
	missingFileMessage    = "has no uploaded file; upload it before the run"
	clientFileURLMessage  = "is set by VoltTest when a run is dispatched; remove it from the definition"

	cloudNonPublicHostMessage = "must not name a local or private network address (localhost, loopback, " +
		"private or link-local, including the cloud metadata address) on VoltTest Cloud, where it would " +
		"reach the load node or its network; use a public address, or run this test headless"
)

// Limits on the files a VoltTest Cloud run can carry. They are part of the
// contract, not operator settings: a backend that took a file over them
// would hand every node a file the node refuses, after the run has started.
const (
	// MaxCloudFileBytes bounds one uploaded multipart file (5 MiB).
	MaxCloudFileBytes = 5 << 20
	// MaxCloudFilesTotalBytes bounds one test's uploaded files together
	// (20 MiB).
	MaxCloudFilesTotalBytes = 20 << 20
	// MaxCloudFileParts bounds the multipart file parts of a definition.
	// Occurrences count, so a path sent by several steps counts once per
	// step: each part costs a download URL in the document that dispatches
	// the run, and that document is small.
	MaxCloudFileParts = 10
)

// CloudProblems reports what VoltTest Cloud refuses in a parsed v2
// definition run on nodes nodes, in this order:
//
//   - a tls client_cert, client_key or ca_cert that is a file path, not
//     inline PEM;
//   - binary request content, per leaf step (steps inside step groups
//     included, at their own paths): the request body_base64, then each
//     multipart file's content_base64, by field name. Cloud nodes cannot
//     receive inline content;
//   - the files entry that brings the definition over MaxCloudFileParts
//     file parts, once, after the per-step refusals;
//   - each run_once and each teardown scenario;
//   - a target.base_url, target.url or absolute step URL whose literal
//     host is local or private: empty, localhost, loopback, unspecified,
//     private or link-local (the cloud metadata address included). A host
//     holding a ${...} reference is not read, non-ASCII characters are
//     not mapped to ASCII as net/http does, and the URL is never repeated.
//
// ${env.*} references are not refused here: a cloud run supplies their
// values. MissingEnvProblems reports the ones it has no value for, so
// call both.
//
// A multipart file given by path is not refused either: it is uploaded out
// of band, and the dispatching backend sets, that is overwrites, every
// file's download_url, not only the empty ones, for the node to download
// the file before the load starts. ClientFileURLProblems reports a
// download_url a submitted definition carries, MissingFileProblems the
// paths a test holds no uploaded file for, and UnuploadedFileProblems the
// files a dispatched definition has no download_url for, so a caller calls
// those too.
//
// A scenario's own load and start_at are not refused here. No current
// refusal depends on nodes; it is kept for callers.
//
// It returns nil for a nil or v1 definition. The result is not capped;
// callers that build a ValidationError bound it.
func CloudProblems(d *Definition, nodes int) []Problem {
	if d == nil || d.IsV1() {
		return nil
	}
	var ps []Problem
	if t := d.TLS; t != nil {
		for _, f := range [...]struct{ path, v string }{
			{"tls.client_cert", t.ClientCert},
			{"tls.client_key", t.ClientKey},
			{"tls.ca_cert", t.CACert},
		} {
			if f.v != "" && !IsInlinePEM(f.v) {
				ps = append(ps, Problem{Path: f.path, Message: cloudPathMessage})
			}
		}
	}
	// parts counts file-part occurrences; over is the entry that crossed
	// MaxCloudFileParts, reported once with the total.
	parts, over := 0, ""
	for i, sc := range d.Scenarios {
		forEachLeaf(sc.Steps, indexPath("scenarios", i), func(sp string, st *Step) {
			rp := sp + ".request"
			r := st.Request
			if r.BodyBase64 != "" {
				ps = append(ps, Problem{Path: rp + ".body_base64", Message: cloudBinaryMessage})
			}
			for _, name := range slices.Sorted(maps.Keys(r.Files)) {
				fp, f := joinPath(rp+".files", name), r.Files[name]
				parts++
				if parts == MaxCloudFileParts+1 {
					over = fp
				}
				if f.ContentBase64 != "" {
					ps = append(ps, Problem{Path: fp + ".content_base64", Message: cloudBinaryMessage})
				}
			}
		})
	}
	if over != "" {
		ps = append(ps, Problem{Path: over, Message: fmt.Sprintf(cloudFilePartsMessage, parts, MaxCloudFileParts)})
	}
	for i, sc := range d.Scenarios {
		sp := indexPath("scenarios", i)
		if sc.RunOnce {
			ps = append(ps, Problem{Path: sp + ".run_once", Message: "run_once" + cloudSetupMessage})
		}
		if sc.Teardown {
			ps = append(ps, Problem{Path: sp + ".teardown", Message: "teardown" + cloudSetupMessage})
		}
	}
	return append(ps, nonPublicHostProblems(d)...)
}

// MissingEnvProblems reports each distinct ${env.*} reference of a parsed
// v2 definition whose name is not in have, at each path where it is
// written: target.base_url, each test-level cookie and then var (each
// sorted by name), then per scenario its cookies and vars, and per leaf
// step (steps inside step groups included, at their own paths) the request
// url, body, each body_json string value, each fields value, each
// multipart file's filename (by field name), each header (sorted by name)
// and the step's cookies. Keys, field names and cookie and var names are
// not scanned, and neither are ${expr: ...} bodies (see ScanTemplate): an
// expression cannot read the environment. Conditions, checks and
// extractors hold literal text, so they are not scanned either.
//
// have holds names, never values: a reference's name is the text after
// "env." up to its first filter "|", and a name whose entry is missing or
// false has no value, so a nil have reports every reference. A reference
// with a default:"..." filter needs no value; a reference without one is
// reported even if another reference to the name has a default. Each name
// is reported once per path as ${env.NAME}, without its filters or their
// arguments; a name the engine refuses is reported without its text,
// default or not. Pair it with CloudProblems, which does not refuse
// ${env.*}. See EnvNames.
//
// It returns nil for a nil or v1 definition. The result is not capped;
// callers that build a ValidationError bound it.
func MissingEnvProblems(d *Definition, have map[string]bool) []Problem {
	if d == nil || d.IsV1() {
		return nil
	}
	var ps []Problem
	forEachTemplate(d, func(path, src string) { ps = appendEnvRefs(ps, path, src, have) })
	return ps
}

// EnvName is one ${env.*} name a definition reads. Optional is set when
// every reference to the name has a default, so a run may leave it out.
type EnvName struct {
	Name     string
	Optional bool
}

// EnvNames returns the distinct ${env.*} names of a parsed v2 definition,
// in first-appearance order over the values MissingEnvProblems scans.
// Callers use it to decide which run values a definition reads and which
// of them a run must supply; a name the engine refuses is left out.
//
// It returns nil for a nil or v1 definition, and for one with no
// ${env.*} reference.
func EnvNames(d *Definition) []EnvName {
	if d == nil || d.IsV1() {
		return nil
	}
	var names []EnvName
	at := map[string]int{}
	forEachTemplate(d, func(_, src string) {
		forEachEnvRef(src, func(name string, hasDefault bool) {
			if !validEnvName(name) {
				return
			}
			i, ok := at[name]
			if !ok {
				at[name] = len(names)
				names = append(names, EnvName{Name: name, Optional: hasDefault})
				return
			}
			names[i].Optional = names[i].Optional && hasDefault
		})
	})
	return names
}

// FilePaths returns the distinct multipart file paths of a parsed v2
// definition, sorted. Steps inside step groups are included. These are the
// paths a caller uploads a file for and keys MissingFileProblems' have on.
//
// It returns nil for a nil or v1 definition, and for one that sends no file
// by path.
func FilePaths(d *Definition) []string {
	if d == nil || d.IsV1() {
		return nil
	}
	seen := map[string]bool{}
	forEachFile(d, func(_ string, f FilePart) {
		if f.Path != "" {
			seen[f.Path] = true
		}
	})
	return slices.Sorted(maps.Keys(seen))
}

// ClientFileURLProblems reports each multipart file of a parsed v2
// definition that carries a download_url, at
// scenarios[i].steps[j].request.files.<name>.download_url, by field name
// and with steps inside step groups at their own paths. The value is never
// repeated.
//
// download_url is dispatch-only, so a submitted definition must not hold
// one: call this where a user's definition arrives (test create and
// update, and dispatch before any URL is set) instead of removing the key,
// and no caller has to walk step groups to find a file a user hid in one.
// It says nothing about which URL is there: on a dispatched document, where
// the backend has set every file's download_url, it reports every file.
//
// It returns nil for a nil or v1 definition. The result is not capped;
// callers that build a ValidationError bound it.
func ClientFileURLProblems(d *Definition) []Problem {
	if d == nil || d.IsV1() {
		return nil
	}
	var ps []Problem
	forEachFile(d, func(fp string, f FilePart) {
		if f.DownloadURL != "" {
			ps = append(ps, Problem{Path: fp + ".download_url", Message: clientFileURLMessage})
		}
	})
	return ps
}

// UnuploadedFileProblems reports each multipart file of a parsed v2
// definition that has a path but no download_url, at
// scenarios[i].steps[j].request.files.<name>.path, by field name and with
// steps inside step groups at their own paths.
//
// The backend sets download_url at dispatch, from the file the test
// uploaded; a file left without one cannot be read on a cloud node. This is
// not part of CloudProblems, because a test is created and updated with
// paths alone, before a file can be uploaded for one: only dispatch needs
// every path uploaded. Run it on the definition a run is dispatched with,
// after the backend has set the URLs: it reads whether a URL is set, not
// whose it is, so it cannot catch one a user submitted
// (ClientFileURLProblems does).
//
// It returns nil for a nil or v1 definition. The result is not capped;
// callers that build a ValidationError bound it.
func UnuploadedFileProblems(d *Definition) []Problem {
	if d == nil || d.IsV1() {
		return nil
	}
	var ps []Problem
	forEachFile(d, func(fp string, f FilePart) {
		if f.Path != "" && f.DownloadURL == "" {
			ps = append(ps, Problem{Path: fp + ".path", Message: unuploadedFileMessage})
		}
	})
	return ps
}

// MissingFileProblems reports each multipart file of a parsed v2 definition
// whose path is not in have, at each path where it is written:
// scenarios[i].steps[j].request.files.<name>.path, by field name and with
// steps inside step groups at their own paths.
//
// have holds definition file paths, never contents or URLs: a path whose
// entry is missing or false has no uploaded file, so a nil have reports
// every file. One path written by several steps is reported once per path,
// as MissingEnvProblems reports one name. FilePaths lists the keys to look
// up, and how a path maps to stored bytes is the caller's business.
//
// It returns nil for a nil or v1 definition. The result is not capped;
// callers that build a ValidationError bound it.
func MissingFileProblems(d *Definition, have map[string]bool) []Problem {
	if d == nil || d.IsV1() {
		return nil
	}
	var ps []Problem
	forEachFile(d, func(fp string, f FilePart) {
		if f.Path != "" && !have[f.Path] {
			ps = append(ps, Problem{Path: fp + ".path", Message: missingFileMessage})
		}
	})
	return ps
}

// forEachFile calls fn with each multipart file of each leaf step of d, by
// field name, and the path of its files entry.
func forEachFile(d *Definition, fn func(fp string, f FilePart)) {
	for i, sc := range d.Scenarios {
		forEachLeaf(sc.Steps, indexPath("scenarios", i), func(sp string, st *Step) {
			r := st.Request
			for _, name := range slices.Sorted(maps.Keys(r.Files)) {
				fn(joinPath(sp+".request.files", name), r.Files[name])
			}
		})
	}
}

// forEachTemplate calls fn with each template value of d and its path, in
// the order MissingEnvProblems lists ${env.*} references.
func forEachTemplate(d *Definition, fn func(path, src string)) {
	if d.Target != nil {
		fn("target.base_url", d.Target.BaseURL)
	}
	forEachMapValue("cookies", d.Cookies, fn)
	forEachMapValue("vars", d.Vars, fn)
	for i, sc := range d.Scenarios {
		sp := indexPath("scenarios", i)
		forEachMapValue(sp+".cookies", sc.Cookies, fn)
		forEachMapValue(sp+".vars", sc.Vars, fn)
		forEachLeaf(sc.Steps, sp, func(stp string, st *Step) {
			rp := stp + ".request"
			r := st.Request
			fn(rp+".url", r.URL)
			fn(rp+".body", r.Body)
			if len(r.BodyJSON) > 0 {
				// Parse has checked body_json; a decode error ends the walk.
				_ = forEachJSONString(r.BodyJSON, rp+".body_json", fn)
			}
			for _, f := range r.Fields {
				fn(joinPath(rp+".fields", f.Name), f.Value)
			}
			for _, name := range slices.Sorted(maps.Keys(r.Files)) {
				fn(joinPath(rp+".files", name)+".filename", r.Files[name].Filename)
			}
			for _, name := range slices.Sorted(maps.Keys(r.Headers)) {
				hp, vs := joinPath(rp+".headers", name), r.Headers[name]
				if len(vs) == 1 {
					fn(hp, vs[0])
					continue
				}
				for k, v := range vs {
					fn(indexPath(hp, k), v)
				}
			}
			forEachMapValue(stp+".cookies", st.Cookies, fn)
		})
	}
}

// forEachMapValue calls fn with each value of m and its path under p, by
// sorted key.
func forEachMapValue(p string, m map[string]string, fn func(path, src string)) {
	for _, k := range slices.Sorted(maps.Keys(m)) {
		fn(joinPath(p, k), m[k])
	}
}

// appendEnvRefs appends a problem at path for each distinct ${env.*} name
// in src that have does not hold, as ${env.NAME} and in source order; a
// name the engine refuses is not echoed. A reference with a default needs
// no value and does not count as seen, so a later reference to the same
// name without one is still reported. ${expr: ...} bodies are not
// scanned; after an expression ScanTemplate cannot read, the rest of src
// is not scanned either.
func appendEnvRefs(ps []Problem, path, src string, have map[string]bool) []Problem {
	var seen map[string]bool
	forEachEnvRef(src, func(name string, hasDefault bool) {
		valid := validEnvName(name)
		if (valid && hasDefault) || seen[name] {
			return
		}
		if seen == nil {
			seen = map[string]bool{}
		}
		seen[name] = true
		if have[name] {
			return
		}
		msg := invalidEnvNameMessage
		if valid {
			msg = "${env." + name + "}" + missingEnvMessage
		}
		ps = append(ps, Problem{Path: path, Message: msg})
	})
	return ps
}

// forEachEnvRef calls fn with the name of each ${env.*} reference in src,
// in source order, and whether its filters hold a default. The name ends
// at the first "|", as the engine splits it; filter arguments are literals
// (a default can be a secret), so fn never sees them. ${expr: ...} bodies
// are not scanned.
func forEachEnvRef(src string, fn func(name string, hasDefault bool)) {
	_ = scanTemplate(src, func(r TemplateRef) {
		if r.Expr {
			return
		}
		rest, isEnv := strings.CutPrefix(r.Body(src), "env.")
		if !isEnv {
			return
		}
		name, filters, hasFilters := strings.Cut(rest, "|")
		fn(name, hasFilters && hasDefaultFilter(filters))
	})
}

// hasDefaultFilter reports whether filters, the text after a reference's
// first "|", holds a default: split on "|" outside double quotes, a filter
// written exactly default:"<text without a double quote>", anywhere in the
// chain. A malformed default is not one. This must match the engine's
// filter parser, which gives a name with no value its default.
func hasDefaultFilter(filters string) bool {
	start, quoted := 0, false
	for i := 0; i <= len(filters); i++ {
		if i < len(filters) {
			if filters[i] == '"' {
				quoted = !quoted
			}
			if quoted || filters[i] != '|' {
				continue
			}
		}
		v, ok := strings.CutPrefix(filters[start:i], `default:"`)
		if ok {
			v, ok = strings.CutSuffix(v, `"`)
		}
		if ok && !strings.Contains(v, `"`) {
			return true
		}
		start = i + 1
	}
	return false
}

// validEnvName is the engine's rule for an env name: letters, digits and
// _, non-empty. Any other name is free text, possibly a secret.
func validEnvName(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c == '_' || '0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z') {
			return false
		}
	}
	return true
}

// forEachJSONString calls fn with each string value in body, a JSON object
// or array, and its path under root (root.a, root.list[0], root["a b"]), in
// document order. Object keys are not visited. It stops at the end of the
// top-level value.
func forEachJSONString(body []byte, root string, fn func(path, s string)) error {
	type frame struct {
		obj  bool
		n    int    // elements so far (arrays)
		path string // the container's path
		cur  string // the current member's path (objects)
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var stack []frame
	wantKey := false
	for {
		tok, err := dec.Token()
		if err != nil {
			return err
		}
		if d, ok := tok.(json.Delim); ok && (d == '}' || d == ']') {
			stack = stack[:len(stack)-1]
			if len(stack) == 0 {
				return nil
			}
			wantKey = stack[len(stack)-1].obj
			continue
		}
		path := root
		if len(stack) == 0 {
			if d, ok := tok.(json.Delim); !ok || (d != '{' && d != '[') {
				return errJSONBody
			}
		} else {
			top := &stack[len(stack)-1]
			switch {
			case top.obj && wantKey:
				k, _ := tok.(string)
				top.cur = joinPath(top.path, k)
				wantKey = false
				continue
			case top.obj:
				path = top.cur
			default:
				path = indexPath(top.path, top.n)
				top.n++
			}
		}
		if d, ok := tok.(json.Delim); ok {
			stack = append(stack, frame{obj: d == '{', path: path})
			wantKey = d == '{'
			continue
		}
		if s, ok := tok.(string); ok {
			fn(path, s)
		}
		wantKey = stack[len(stack)-1].obj
	}
}
