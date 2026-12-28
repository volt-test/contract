package definition

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"
)

// UpgradeOptions adjust what UpgradeV1 writes.
type UpgradeOptions struct {
	// Name replaces name when it is not blank.
	Name string
	// Thresholds are appended to the test-level thresholds as written.
	Thresholds []string
	// RegionConfig replaces region_config when it is non-nil.
	RegionConfig []RegionWeight
}

// UpgradeNote is one change UpgradeV1 made. Path locates the value in the
// v1 text for converted and dropped notes (where it would be, if absent)
// and in the "2.0" text for added ones; "" is the whole definition. Code
// is stable (see the README section "Upgrading a v1 definition").
type UpgradeNote struct {
	Path    string `json:"path"`
	Kind    string `json:"kind"`    // "converted", "dropped" or "added"
	Code    string `json:"code"`    // stable; see the README
	Message string `json:"message"` // never carries a value from the definition
}

// Upgrade is the result of UpgradeV1.
type Upgrade struct {
	// Definition is the "2.0" text: 2-space indented JSON, with
	// expected_statuses on one line, without HTML escaping or a trailing
	// newline.
	Definition []byte
	// Notes are in document order, then by code.
	Notes []UpgradeNote
	// Problems are what the "2.0" text cannot carry from the v1 one, then
	// Parse's and JSONSelectorProblems' problems with it; empty means it
	// parses.
	Problems []Problem
}

// ErrNotV1 is returned by UpgradeV1 for a definition that declares a
// schema_version other than v1.
var ErrNotV1 = errors.New("definition: not a v1 definition")

// The note kinds.
const (
	noteConverted = "converted"
	noteDropped   = "dropped"
	noteAdded     = "added"
)

// noteText is the kind and message of a note code.
type noteText struct{ kind, msg string }

// noteTexts holds every note code UpgradeV1 writes except
// validate_to_check, whose message names the validator type.
var noteTexts = map[string]noteText{
	"unknown_key":            {noteDropped, "Left out: 1.x ignored this key."},
	"no_effect":              {noteDropped, "Left out: it changed nothing in 1.x cloud runs."},
	"wrong_type":             {noteDropped, "Left out: the value has the wrong JSON type, so 1.x read it as absent."},
	"duration_unread":        {noteConverted, "Left out: it is not a positive Go duration such as 30s, so 1.x read it as zero. 2.0 would read it, think_time ranges such as 1s-3s included."},
	"stop_grace":             {noteAdded, "Added as 0s: 1.x stopped every virtual user when the duration ended, while 2.0 would let a running iteration finish for up to 30s."},
	"initial_virtual_users":  {noteAdded, "Added as 0: 1.x started the first stage from 0 virtual users, while 2.0 would start from 1."},
	"ramp_down_grace":        {noteAdded, "Added as 0s: 1.x removed virtual users at once when a stage lowered the target, while 2.0 would let a running iteration finish for up to 30s."},
	"v1_http":                {noteAdded, "Added: 1.x never followed redirects (the 3xx response was the result) and bounded connecting and the TLS handshake only by the request timeout. 2.0 would follow redirects and allow 10s for each."},
	"expected_statuses":      {noteAdded, "Added with every code from 200 to 499: 1.x counted those responses as successful, while 2.0 would count only 200-399. A step's status check still decides for its own step."},
	"cookies_off":            {noteAdded, "Added as false: 1.x kept no cookies unless asked, while 2.0 keeps them by default."},
	"cookie_jar":             {noteConverted, "1.x sent every cookie it kept with every request, in every scenario, for as long as the virtual user ran; 2.0 follows each cookie's domain, path, expiry and Secure rules, and every iteration starts with no cookies unless its scenario has a once_per_vu step."},
	"data_defaults":          {noteAdded, "Added as sequential: with no mode, 1.x read the first row on every iteration, which 2.0 cannot express; 2.0 reads the rows in turn."},
	"data_format_json":       {noteConverted, "1.x cloud runs refused a data format other than csv; 2.0 reads json data."},
	"header_merged":          {noteConverted, "The header and headers maps are merged into headers, as the backend merges them for a 1.x run; headers wins a clash."},
	"header_clash":           {noteDropped, "Left out: another header of the step differs from it only in case. 1.x sent only one of them; the headers entry is kept."},
	"header_first_value":     {noteConverted, "Only the first value is kept: 1.x sent only that one."},
	"host_header":            {noteDropped, "Left out: 1.x sent requests with the URL's host and ignored a Host header, while 2.0 would send it."},
	"json_null_expected":     {noteConverted, "The expected value is null, so the check tests that the value is null."},
	"json_equals_strict":     {noteConverted, "2.0 compares exactly: 1.x also matched a number written as a string, true and false against the strings \"true\" and \"false\", and long numbers only to float64 precision."},
	"name_deduped":           {noteConverted, "Renamed with a numbered suffix: another check of the step has the same name."},
	"status_code_integer":    {noteConverted, "The expected status code has a fraction, which 1.x dropped; so does the check."},
	"status_outside_success": {noteConverted, "1.x counted a response with this status as failed even when the validator passed; the 2.0 status check counts it as successful."},
	"extract_required":       {noteConverted, "Made required with on_fail fail: a miss failed the request in 1.x, while a 2.0 extractor that is not required never fails. A miss now also fails the run."},
	"extract_json_values":    {noteConverted, "1.x wrote numbers through float64 (large ones in exponent form), objects and arrays in Go syntax and a JSON null as text; 2.0 writes the JSON value as it is and treats null as a miss."},
	"body_cap":               {noteConverted, "2.0 keeps the first 1 MiB of a response body for checks and extractors; 1.x read whole bodies."},
	"target_url_missing":     {noteConverted, "1.x cloud runs refused a test without a target URL, so this test never ran there; 2.0 runs it against the absolute URLs of its steps."},
	"json_wildcard":          {noteConverted, "1.x read [*] in this selector as part of a key name, so the extractor always missed and failed the request; 2.0 reads [*] as every element of an array."},
	"json_root_index":        {noteConverted, "1.x read the index after $ at the start of this selector as part of a key name and could not read a document that is an array, so the extractor always missed and failed the request; 2.0 reads it as an index into a document that is an array."},
	"omitted_keys":           {noteDropped, "Left out: more keys than the notes name. Past the first 1000, the keys 1.x ignored or that changed nothing in 1.x cloud runs are not listed one by one."},
	"template_refs":          {noteConverted, "1.x replaced a ${name} reference with its variable, or with nothing when it was unset, and had no built-ins. 2.0 sends a reference to an unknown name as written and fills built-ins such as ${uuid}, ${env.NAME} and ${expr: ...}. A value extracted in an earlier iteration, or extracted or read from a data file by another scenario, is unset in 2.0."},
}

// validateMessages is the validate_to_check message for each v1
// validator type.
var validateMessages = map[string]string{
	"status_code": "This status_code validator is now a status check, which fails the request and the run when it fails. 1.x stopped at a step's first failed validator; 2.0 evaluates every check.",
	"json":        "This json validator is now a json check with on_fail fail, which fails the request and the run when it fails. 1.x stopped at a step's first failed validator; 2.0 evaluates every check.",
	"header":      "This header validator is now a header check with on_fail fail, which fails the request and the run when it fails. 2.0 passes when any value of a repeated header matches, and a missing header no longer equals an empty value. 1.x stopped at a step's first failed validator; 2.0 evaluates every check.",
}

// The messages of the problems UpgradeV1 adds for what 2.0 cannot carry.
const (
	upgradeValidatorTypeMessage = "is not a 1.x validator type (status_code, json or header); 1.x cloud runs refused the test"
	upgradeStatusMessage        = "must be a number: 1.x cloud runs refused a status_code validator without one"
	upgradeStatusRangeMessage   = "is not an HTTP status code"
	upgradeHeaderMessage        = "must be a string: 1.x cloud runs refused a header validator without one"
	upgradeJSONMessage          = "must be a string, a number, true, false or null: 1.x never passed a json validator with an object or array, and a 2.0 check compares single values"
)

// v1CloudReads are the loose v1 fields the cloud engine reads.
var v1CloudReads = MustReadSet(
	"scenarios[].steps[].request.headers",
	"scenarios[].data_config.data_download_url")

// v1OnlyTopKeys are the top-level v1-only keys, which the cloud engine
// does not read.
var v1OnlyTopKeys = []string{"weights", "report_type", "cloud", "api_key", "cloud_timeout", "existing_test_id", "skip_lookup"}

// UpgradeV1 converts a v1 definition into a "2.0" definition that runs the
// way the v1 cloud engine ran it. Where a 2.0 default differs from v1, the
// v1 behaviour is written explicitly when 2.0 can express it, and noted
// otherwise; every key left out is noted. The README section "Upgrading a
// v1 definition" lists the rules and note codes.
//
// It returns ErrNotV1 when data declares another schema_version, Parse's
// error when Parse refuses data, and a *ValidationError when data has a
// V1TypeProblem in a field the cloud engine reads. Everything else is in
// the Upgrade's Notes or Problems. The same data and opts give the same
// result.
func UpgradeV1(data []byte, opts UpgradeOptions) (*Upgrade, error) {
	top, err := decodeTop(data)
	if err != nil {
		return nil, &SyntaxError{Err: err}
	}
	version, declared, err := peekVersion(top)
	if err != nil {
		return nil, err
	}
	if version.Major != 1 {
		return nil, ErrNotV1
	}
	if err := CheckSupported(version, SupportedSchemaVersions()); err != nil {
		return nil, err
	}
	var drops dropRecorder
	d, doc, err := readV1(data, declared, &drops)
	if err != nil {
		return nil, err
	}
	if ps := d.V1TypeProblemsIn(v1CloudReads); len(ps) > 0 {
		return nil, &ValidationError{Problems: ps}
	}
	u := &upgrader{drops: drops.keys, omitted: drops.omitted > 0, present: topKeys(doc)}
	// A second decode of the same document with the same key rules gives
	// each validator's expected value as written.
	_ = json.Unmarshal(doc, &u.raw)
	for _, p := range d.V1TypeProblems {
		u.note(p.Path, "wrong_type")
	}
	out := u.convert(d, opts)
	text, err := marshalUpgrade(out)
	if err != nil {
		return nil, err
	}
	problems := append([]Problem{}, u.problems...)
	problems = append(problems, reparseProblems(text)...)
	problems = append(problems, JSONSelectorProblems(out)...)
	return &Upgrade{Definition: text, Notes: u.sortedNotes(), Problems: problems}, nil
}

// v1RawDoc mirrors the path to each validator's expected value with the
// same json names, so encoding/json picks the same winner among duplicate
// and case-variant keys as it does for the Definition.
type v1RawDoc struct {
	Scenarios []struct {
		Steps []struct {
			Validate []struct {
				Expected json.RawMessage `json:"expected"`
			} `json:"validate"`
		} `json:"steps"`
	} `json:"scenarios"`
}

type upgrader struct {
	notes    []UpgradeNote
	problems []Problem
	drops    []droppedKey
	omitted  bool            // the recorder dropped keys beyond drops
	present  map[string]bool // canonical top-level keys in the rewritten document
	raw      v1RawDoc
	bodyCap  bool
	template bool
}

func (u *upgrader) note(path, code string) {
	t := noteTexts[code]
	u.notes = append(u.notes, UpgradeNote{Path: path, Kind: t.kind, Code: code, Message: t.msg})
}

func (u *upgrader) problem(path, msg string) {
	u.problems = append(u.problems, Problem{Path: path, Message: msg})
}

// dropsAt notes the dropped keys of the object at parent, in the order
// they were written, and forgets them.
func (u *upgrader) dropsAt(parent string) {
	kept := u.drops[:0]
	for _, dk := range u.drops {
		if dk.parent != parent {
			kept = append(kept, dk)
			continue
		}
		if dk.v2Only {
			// v1 readers drop a v2-only key unread.
			u.note(dk.path, "no_effect")
		} else {
			u.note(dk.path, "unknown_key")
		}
	}
	u.drops = kept
}

// sortedNotes groups the notes by path, in the order each path first
// appears, sorts each group by code and drops repeats.
func (u *upgrader) sortedNotes() []UpgradeNote {
	first := map[string]int{}
	for i, n := range u.notes {
		if _, ok := first[n.Path]; !ok {
			first[n.Path] = i
		}
	}
	notes := slices.Clone(u.notes)
	slices.SortStableFunc(notes, func(a, b UpgradeNote) int {
		if d := first[a.Path] - first[b.Path]; d != 0 {
			return d
		}
		return strings.Compare(a.Code, b.Code)
	})
	notes = slices.CompactFunc(notes, func(a, b UpgradeNote) bool { return a.Path == b.Path && a.Code == b.Code })
	if notes == nil {
		notes = []UpgradeNote{}
	}
	return notes
}

// topKeys returns the canonical names of the top-level keys of the
// rewritten v1 document.
func topKeys(doc []byte) map[string]bool {
	fields := fieldsOf(reflect.TypeOf(v1Wrapper{}))
	out := map[string]bool{}
	_ = forEachMember(bytes.TrimSpace(doc), func(k, _, _ []byte) {
		if name, _, ok := fields.lookupFold(k); ok {
			out[name] = true
		}
	})
	return out
}

// positiveDuration reports whether v1 reads s as a duration above zero.
func positiveDuration(s string) bool {
	d, err := time.ParseDuration(s)
	return err == nil && d > 0
}

// defaultRequestTimeout is the request timeout of both formats when
// http_timeout is absent or not a positive duration.
const defaultRequestTimeout = "30s"

func (u *upgrader) convert(d *Definition, opts UpgradeOptions) *Definition {
	v := V2_0
	out := &Definition{SchemaVersion: &v, Name: d.Name, Description: d.Description}
	u.dropsAt("")
	if strings.TrimSpace(opts.Name) != "" {
		out.Name = opts.Name
	}

	if len(d.Stages) == 0 {
		out.VirtualUsers = d.VirtualUsers
		if positiveDuration(d.Duration) {
			out.Duration = d.Duration
			out.StopGrace = "0s"
			u.note("stop_grace", "stop_grace")
		} else if d.Duration != "" {
			u.note("duration", "duration_unread")
		}
		if positiveDuration(d.RampUp) {
			out.RampUp = d.RampUp
		} else if d.RampUp != "" {
			u.note("ramp_up", "duration_unread")
		}
	} else {
		out.Stages = slices.Clone(d.Stages)
		for k := range d.Stages {
			u.dropsAt(indexPath("stages", k))
		}
		zero := 0
		out.InitialVirtualUsers = &zero
		out.StopGrace = "0s"
		out.RampDownGrace = "0s"
		u.note("initial_virtual_users", "initial_virtual_users")
		u.note("stop_grace", "stop_grace")
		u.note("ramp_down_grace", "ramp_down_grace")
		// The v1 staged executor runs the stages alone.
		if d.VirtualUsers != 0 {
			u.note("virtual_users", "no_effect")
		}
		if d.Duration != "" {
			u.note("duration", "no_effect")
		}
		if d.RampUp != "" {
			u.note("ramp_up", "no_effect")
		}
	}

	timeout := defaultRequestTimeout
	if positiveDuration(d.HTTPTimeout) {
		out.HTTPTimeout = d.HTTPTimeout
		timeout = d.HTTPTimeout
	} else if d.HTTPTimeout != "" {
		// Both formats then use 30s.
		u.note("http_timeout", "no_effect")
	}
	out.HTTPDebug = d.HTTPDebug
	off := false
	out.HTTP = &HTTPOptions{FollowRedirects: &off, ConnectTimeout: timeout, TLSHandshakeTimeout: timeout}
	u.note("http", "v1_http")
	out.ExpectedStatuses = make([]int, 0, 300)
	for code := 200; code <= 499; code++ {
		out.ExpectedStatuses = append(out.ExpectedStatuses, code)
	}
	u.note("expected_statuses", "expected_statuses")

	if t := d.Target; t != nil {
		u.dropsAt("target")
		if t.URL != "" {
			out.Target = &Target{URL: t.URL}
		}
		if t.IdleTimeout != "" {
			u.note("target.idle_timeout", "no_effect")
		}
	}
	if out.Target == nil {
		u.note("target.url", "target_url_missing")
	}
	for _, k := range v1OnlyTopKeys {
		if u.present[k] {
			u.note(k, "no_effect")
		}
	}

	for i, sc := range d.Scenarios {
		out.Scenarios = append(out.Scenarios, u.scenario(indexPath("scenarios", i), i, sc))
	}
	if u.bodyCap {
		u.note("", "body_cap")
	}
	if u.template {
		u.note("", "template_refs")
	}
	if u.omitted {
		u.note("", "omitted_keys")
	}

	for _, s := range opts.Thresholds {
		out.Thresholds = append(out.Thresholds, ThresholdConfig{Expr: s})
	}
	out.RegionConfig = slices.Clone(d.RegionConfig)
	for k := range d.RegionConfig {
		u.dropsAt(indexPath("region_config", k))
	}
	if opts.RegionConfig != nil {
		out.RegionConfig = slices.Clone(opts.RegionConfig)
	}
	// Keys dropped below a value the walk above does not visit.
	for len(u.drops) > 0 {
		u.dropsAt(u.drops[0].parent)
	}
	return out
}

// thinkTime keeps a think_time v1 read as a positive duration.
func (u *upgrader) thinkTime(path, s string) string {
	if positiveDuration(s) {
		return s
	}
	if s != "" {
		u.note(path, "duration_unread")
	}
	return ""
}

func (u *upgrader) scenario(sp string, i int, sc Scenario) Scenario {
	u.dropsAt(sp)
	out := Scenario{Name: sc.Name, Description: sc.Description, Weight: sc.Weight}
	out.ThinkTime = u.thinkTime(sp+".think_time", sc.ThinkTime)
	keep := sc.AutoHandleCookies != nil && *sc.AutoHandleCookies
	out.AutoHandleCookies = &keep
	switch {
	case keep:
		u.note(sp+".auto_handle_cookies", "cookie_jar")
	case sc.AutoHandleCookies == nil:
		u.note(sp+".auto_handle_cookies", "cookies_off")
	}
	if dc := sc.DataConfig; dc != nil {
		dp := sp + ".data_config"
		u.dropsAt(dp)
		if dc.DataSource == "" && dc.DataContent == "" && dc.DataDownloadURL == "" {
			// v1 loads no data without a source.
			u.note(dp, "no_effect")
		} else {
			out.DataConfig = &DataConfig{
				DataSource:  dc.DataSource,
				DataContent: dc.DataContent,
				DataFormat:  dc.DataFormat,
				HasHeader:   dc.HasHeader,
				Mode:        dc.Mode,
			}
			if dc.DataDownloadURL != "" {
				// The backend sets it when a run starts.
				u.note(dp+".data_download_url", "no_effect")
			}
			if dc.DataFormat == "json" {
				u.note(dp+".data_format", "data_format_json")
			}
			if dc.Mode == "" {
				out.DataConfig.Mode = "sequential"
				u.note(dp+".mode", "data_defaults")
			}
		}
	}
	for j, st := range sc.Steps {
		out.Steps = append(out.Steps, u.step(indexPath(sp+".steps", j), i, j, st))
	}
	return out
}

func (u *upgrader) step(stp string, i, j int, st Step) Step {
	u.dropsAt(stp)
	rp := stp + ".request"
	u.dropsAt(rp)
	out := Step{
		Name: st.Name,
		Request: Request{
			Method:  st.Request.Method,
			URL:     st.Request.URL,
			Body:    st.Request.Body,
			Headers: u.headers(rp, st.Request),
		},
	}
	if hasRef(out.Request.URL) || hasRef(out.Request.Body) {
		u.template = true
	}
	for _, vs := range out.Request.Headers {
		for _, v := range vs {
			if hasRef(v) {
				u.template = true
			}
		}
	}

	labels := map[string]bool{}
	for k, e := range st.Extract {
		ep := indexPath(stp+".extract", k)
		u.dropsAt(ep)
		out.Extract = append(out.Extract, Extract{
			VariableName: e.VariableName,
			Selector:     e.Selector,
			Attribute:    e.Attribute,
			Type:         e.Type,
			Required:     true,
			OnFail:       FailFail,
		})
		u.note(ep, "extract_required")
		switch e.Type {
		case "json":
			u.note(ep, "extract_json_values")
			if strings.Contains(e.Selector, "[*]") {
				u.note(ep+".selector", "json_wildcard")
			}
			if strings.HasPrefix(e.Selector, "$[") {
				u.note(ep+".selector", "json_root_index")
			}
			u.bodyCap = true
		case "regex", "html":
			u.bodyCap = true
		}
		labels[e.Label()] = true
	}
	for k, val := range st.Validate {
		vp := indexPath(stp+".validate", k)
		u.dropsAt(vp)
		c, ok := u.check(vp, i, j, k, val)
		if !ok {
			continue
		}
		if l := c.Label(); labels[l] {
			for n := 2; ; n++ {
				name := l + " (" + strconv.Itoa(n) + ")"
				if !labels[name] {
					c.Name = name
					break
				}
			}
			u.note(vp, "name_deduped")
		}
		labels[c.Label()] = true
		out.Checks = append(out.Checks, c)
	}
	out.ThinkTime = u.thinkTime(stp+".think_time", st.ThinkTime)
	return out
}

func hasRef(s string) bool { return strings.Contains(s, "${") }

// check converts the validator at vp, scenarios[i].steps[j].validate[k].
// ok is false when 2.0 cannot express it; the problem is recorded.
func (u *upgrader) check(vp string, i, j, k int, v LegacyValidator) (Check, bool) {
	c := Check{}
	if strings.TrimSpace(v.Name) != "" {
		c.Name = v.Name
	}
	switch v.Type {
	case "status_code":
		f, ok := v.Expected.(float64)
		if !ok {
			u.problem(vp+".expected", upgradeStatusMessage)
			return Check{}, false
		}
		if math.Abs(f) >= 1e6 {
			u.problem(vp+".expected", upgradeStatusRangeMessage)
			return Check{}, false
		}
		code := int(f) // v1 truncated it too
		if float64(code) != f {
			u.note(vp, "status_code_integer")
		}
		if code < 200 || code > 499 {
			u.note(vp, "status_outside_success")
		}
		c.Type, c.In = CheckStatus, []int{code}
	case "json":
		c.Type, c.Selector, c.OnFail = CheckJSON, v.Selector, FailFail
		raw := u.expected(i, j, k, v.Expected)
		switch {
		case len(raw) == 0 || string(raw) == "null":
			c.Is = "null"
			u.note(vp, "json_null_expected")
		case raw[0] == '"':
			s, _ := v.Expected.(string)
			e := StringScalar(s)
			c.Equals = &e
			if s == "true" || s == "false" || isNumberLiteral([]byte(s)) {
				u.note(vp, "json_equals_strict")
			}
		case raw[0] == 't' || raw[0] == 'f':
			e := BoolScalar(raw[0] == 't')
			c.Equals = &e
			u.note(vp, "json_equals_strict")
		case isNumberLiteral(raw):
			e := NumberScalar(json.Number(raw))
			c.Equals = &e
			u.note(vp, "json_equals_strict")
		default:
			u.problem(vp+".expected", upgradeJSONMessage)
			return Check{}, false
		}
		u.bodyCap = true
	case "header":
		s, ok := v.Expected.(string)
		if !ok {
			u.problem(vp+".expected", upgradeHeaderMessage)
			return Check{}, false
		}
		e := StringScalar(s)
		c.Type, c.Selector, c.Equals, c.OnFail = CheckHeader, v.Selector, &e, FailFail
	default:
		u.problem(vp+".type", upgradeValidatorTypeMessage)
		return Check{}, false
	}
	u.notes = append(u.notes, UpgradeNote{Path: vp, Kind: noteConverted, Code: "validate_to_check", Message: validateMessages[v.Type]})
	return c, true
}

// expected returns the expected value of scenarios[i].steps[j].validate[k]
// as written, trimmed; nil when it is absent. decoded is the value Parse
// read, used if the second decode did not line up with it.
func (u *upgrader) expected(i, j, k int, decoded any) json.RawMessage {
	sc := u.raw.Scenarios
	if i < len(sc) && j < len(sc[i].Steps) && k < len(sc[i].Steps[j].Validate) {
		return bytes.TrimSpace(sc[i].Steps[j].Validate[k].Expected)
	}
	if decoded == nil {
		return nil
	}
	b, _ := json.Marshal(decoded)
	return b
}

// headers merges a request's header and headers maps as the backend does
// for a v1 run (headers wins an exact clash), then keeps one key of each
// set of keys that differ only in case, the first headers key in byte
// order, else the first header key. A Host header is left out (v1 never
// sent it) and a header keeps its first value.
func (u *upgrader) headers(rp string, r Request) map[string]HeaderValues {
	if r.Header != nil && r.Headers != nil {
		u.note(rp, "header_merged")
	}
	type entry struct {
		key, path   string
		vals        HeaderValues
		fromHeaders bool
	}
	union := map[string]entry{}
	for k, v := range r.Header {
		union[k] = entry{key: k, path: joinPath(rp+".header", k), vals: HeaderValues{v}}
	}
	for k, v := range r.Headers {
		union[k] = entry{key: k, path: joinPath(rp+".headers", k), vals: v, fromHeaders: true}
	}
	keys := make([]string, 0, len(union))
	for k := range union {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var groups [][]entry
	index := map[string]int{}
	for _, k := range keys {
		fold := strings.ToLower(k)
		g, ok := index[fold]
		if !ok {
			g = len(groups)
			index[fold] = g
			groups = append(groups, nil)
		}
		groups[g] = append(groups[g], union[k])
	}
	var out map[string]HeaderValues
	for _, g := range groups {
		keep := 0
		for n, e := range g {
			if e.fromHeaders {
				keep = n
				break
			}
		}
		for n, e := range g {
			if n != keep {
				u.note(e.path, "header_clash")
			}
		}
		e := g[keep]
		if strings.EqualFold(e.key, "Host") {
			u.note(e.path, "host_header")
			continue
		}
		vals := e.vals
		switch {
		case len(vals) == 0:
			vals = HeaderValues{""} // a v1 null, sent as an empty value
		case len(vals) > 1:
			u.note(e.path, "header_first_value")
			vals = vals[:1]
		}
		if out == nil {
			out = map[string]HeaderValues{}
		}
		out[e.key] = vals
	}
	return out
}

// marshalUpgrade writes the "2.0" text. Request.MarshalJSON escapes <, >
// and & itself whatever the encoder says, so those escapes are undone; the
// 300 codes of expected_statuses go on one line.
func marshalUpgrade(d *Definition) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(d); err != nil {
		return nil, err
	}
	return inlineExpectedStatuses(unescapeHTML(bytes.TrimRight(buf.Bytes(), "\n"))), nil
}

// inlineExpectedStatuses writes the top-level expected_statuses array of
// 2-space indented text on one line, as [200, 201, ...]. The indented
// encoder escapes every newline inside a string, so the key's line at
// exactly two spaces is the top-level key; an array of anything but
// integers is left as it is.
func inlineExpectedStatuses(b []byte) []byte {
	key := []byte("\n  \"expected_statuses\": [")
	i := bytes.Index(b, key)
	if i < 0 {
		return b
	}
	start := i + len(key)
	end := bytes.IndexByte(b[start:], ']')
	if end < 0 {
		return b
	}
	end += start
	items := bytes.Split(b[start:end], []byte(","))
	out := make([]byte, 0, len(b))
	out = append(out, b[:start]...)
	for n, item := range items {
		item = bytes.TrimSpace(item)
		if len(item) == 0 || len(bytes.Trim(item, "0123456789")) > 0 {
			return b
		}
		if n > 0 {
			out = append(out, ", "...)
		}
		out = append(out, item...)
	}
	out = append(out, b[end:]...)
	return out
}

// unescapeHTML turns the \u003c, \u003e and \u0026 escapes encoding/json
// writes inside JSON strings back into <, > and &.
func unescapeHTML(b []byte) []byte {
	if !bytes.Contains(b, []byte(`\u00`)) {
		return b
	}
	out := make([]byte, 0, len(b))
	in := false
	for i := 0; i < len(b); i++ {
		c := b[i]
		switch {
		case !in:
			in = c == '"'
		case c == '"':
			in = false
		case c == '\\' && i+1 < len(b):
			if b[i+1] == 'u' && i+5 < len(b) {
				switch string(b[i+2 : i+6]) {
				case "003c":
					out, i = append(out, '<'), i+5
					continue
				case "003e":
					out, i = append(out, '>'), i+5
					continue
				case "0026":
					out, i = append(out, '&'), i+5
					continue
				}
			}
			out = append(out, c, b[i+1])
			i++
			continue
		}
		out = append(out, c)
	}
	return out
}

// reparseProblems returns the problems Parse finds in the "2.0" text.
func reparseProblems(text []byte) []Problem {
	_, err := Parse(text)
	if err == nil {
		return nil
	}
	var ve *ValidationError
	var ue *UnknownFieldError
	switch {
	case errors.As(err, &ve):
		return ve.Problems
	case errors.As(err, &ue):
		ps := make([]Problem, len(ue.Paths))
		for i, p := range ue.Paths {
			ps[i] = Problem{Path: p, Message: "is not a schema_version 2.0 key"}
		}
		return ps
	}
	return []Problem{{Message: strings.TrimPrefix(err.Error(), "definition: ")}}
}
