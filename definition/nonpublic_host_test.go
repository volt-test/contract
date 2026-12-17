package definition_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/volt-test/contract/definition"
)

const cloudNonPublicHost = "must not name a local or private network address (localhost, loopback, " +
	"private or link-local, including the cloud metadata address) on VoltTest Cloud, where it would " +
	"reach the load node or its network; use a public address, or run this test headless"

// nonPublicHostRefused are step URLs whose literal host VoltTest Cloud
// refuses.
var nonPublicHostRefused = []string{
	// No host: net/http dials the local machine.
	"http://:8080/",
	"http://u@:8080/x",
	"http://:${env.P}/",
	"http://${env.U}@:80/",
	// net/http drops an empty port's ':' before reading the host and port.
	"http://::",
	"https://::",
	"http://u@::/",
	"http://localhost::/",
	"http://127.0.0.1::/",
	"http://169.254.169.254::/",
	"http://10.0.0.1:80:/",
	"http://[::1]:/",
	"http://::1:80:/",
	"http://fe80::1:80:/",
	"http://fe80::abcd:/",
	"http://10.0.0.1:${env.P}:/",
	// localhost and names under it.
	"http://localhost",
	"HTTP://LocalHost:8080/x",
	"http://localhost./",
	"http://api.localhost",
	"http://api.localhost:8080/x",
	"http://a.b.LOCALHOST./",
	// Loopback and unspecified, in every spelling.
	"http://127.0.0.1",
	"http://127.255.255.254:9/",
	"http://127.1",
	"http://2130706433",
	"http://0x7f000001",
	"http://0177.0.0.1",
	"http://0x7f.1",
	"http://0.0.0.0",
	"http://0",
	"http://[::1]",
	"http://[0:0:0:0:0:0:0:1]",
	"http://[::1%25lo0]",
	"http://[::ffff:127.0.0.1]",
	"http://[::]",
	"http://[::ffff:0.0.0.0]",
	"http://127.0.0.1%25x/",
	// Private ranges, at both ends.
	"http://10.0.0.0",
	"http://10.0.0.1",
	"http://10.255.255.255",
	"http://172.16.0.0",
	"http://172.31.255.255",
	"http://192.168.0.0",
	"http://192.168.1.1",
	"http://192.168.255.255",
	"http://[fc00::]",
	"http://[fd12:3456::1]",
	"http://[fdff:ffff:ffff:ffff:ffff:ffff:ffff:ffff]",
	// Link-local, the cloud metadata address included.
	"http://169.254.0.0",
	"http://169.254.169.254/latest/meta-data/",
	"http://169.254.255.255",
	"http://[fe80::]",
	"http://[fe80::1]",
	"http://[fe80::1%25en0]",
	"http://[febf:ffff:ffff:ffff:ffff:ffff:ffff:ffff]",
	// IPv4-mapped IPv6 and legacy IPv4 forms of the ranges.
	"http://[::ffff:10.0.0.1]",
	"http://[::ffff:169.254.169.254]",
	"http://[::ffff:a9fe:a9fe]",
	"http://10.1",
	"http://0xa9fea9fe",
	"http://0XA9FEA9FE",
	"http://2852039166",
	"http://0251.0376.0251.0376",
	"http://169.254.43518",
	"http://0xac100000",
	"http://0xc0a80001",
	// Userinfo, fragments and brackets around the host.
	"http://user:pw@localhost/",
	"http://a@b@localhost/",
	"http://user@10.0.0.1:8080/x",
	"http://localhost#@example.com",
	"http://%6c%6fcalhost/",
	"http://local%68ost/",
	"http://[localhost]/",
	"http://[127.0.0.1]/",
	"http://[169.254.169.254]/",
	"http://0[::]",
	"http://x[::1]/",
	"http://example.com[fe80::1]:80/",
	"http://[::1]]/",
	// A templated port or userinfo does not hide a literal host.
	"http://${env.U}@127.0.0.1/",
	"http://localhost:${env.P}/",
	"http://10.0.0.1:${env.P}/x",
	// A port of reference text alone can render empty, and net/http then
	// reads the host before it.
	"http://169.254.169.254::${env.P}/",
	"http://localhost::${env.P}/",
	"http://::${env.P}/",
	"http://::::${env.P}/",
	"http://::1::${env.P}/",
	"http://fe80::1::${env.P}/",
	"http://10.0.0.1::${env.P}${env.Q}/",
	"http://10.0.0.1:80:${env.P}/",
	"http://${env.U}@127.0.0.1::${env.P}/",
	// A '/' inside a reference does not end the authority.
	"http://${expr: \"a/b\"}@localhost/",
}

// nonPublicHostAccepted are step URLs VoltTest Cloud accepts: public
// lookalikes, the public neighbours of each refused range, and templated
// hosts.
var nonPublicHostAccepted = []string{
	"http://example.com",
	"http://localhost.example.com",
	"http://notlocalhost.test",
	"http://localhostx.test",
	"http://notlocalhost",
	"http://my-localhost./",
	"https://169.254.169.254.example.com/",
	"http://10.0.0.1.example.com/",
	"http://126.255.255.255",
	"http://128.0.0.0",
	"http://9.255.255.255",
	"http://11.0.0.0",
	"http://172.15.255.255",
	"http://172.32.0.0",
	"http://192.167.255.255",
	"http://192.169.0.0",
	"http://169.253.255.255",
	"http://169.255.0.0",
	"http://[::2]",
	"http://[2001:db8::1]",
	"http://[::ffff:11.0.0.0]",
	"http://[fbff:ffff:ffff:ffff:ffff:ffff:ffff:ffff]",
	"http://[fe00::]",
	"http://[fe7f:ffff:ffff:ffff:ffff:ffff:ffff:ffff]",
	"http://[fec0::]",
	// Legacy forms of the neighbours.
	"http://11.1",
	"http://0xac0fffff",
	"http://0xac200000",
	"http://0xa9fdffff",
	"http://2852061184",
	"http://0x",
	"http://1.2.3.4.5",
	"http://0x1.0x1.0x1.0x1.0x1",
	"http://4294967296",
	"http://08.0.0.1",
	// The '@', '?' and '/' after the host are not userinfo.
	"http://example.com#@localhost/",
	"http://example.com?@localhost",
	"http://example.com/@localhost",
	"http://localhost:80@example.com/",
	"http://localhost[2001:db8::1]/",
	"http://example.com::/",
	"http://192.0.2.1:80:/",
	// A port that is not reference text alone, or a public host.
	"http://169.254.169.254::0/",
	"http://169.254.169.254::8${env.P}/",
	"http://192.0.2.1::${env.P}/",
	// Templated hosts are skipped.
	"http://${env.HOST}/",
	"http://${env.H}.localhost/",
	"${env.BASE}/x",
}

// stepURLDoc is a 2.0 definition whose one step requests u.
func stepURLDoc(t *testing.T, u string) []byte {
	t.Helper()
	q, err := json.Marshal(u)
	if err != nil {
		t.Fatal(err)
	}
	return cloudStepsDoc(`{}`, `{"name": "a", "request": {"method": "GET", "url": `+string(q)+`}}`)
}

// A literal local or private host in an absolute step URL is refused at
// that URL; a public one, a lookalike and a templated host are not.
func TestCloudProblemsNonPublicHost(t *testing.T) {
	for _, tc := range []struct {
		urls   []string
		refuse bool
	}{{nonPublicHostRefused, true}, {nonPublicHostAccepted, false}} {
		for _, u := range tc.urls {
			t.Run(u, func(t *testing.T) {
				var want []definition.Problem
				if tc.refuse {
					want = []definition.Problem{{Path: "scenarios[0].steps[0].request.url", Message: cloudNonPublicHost}}
				}
				wantCloudProblems(t, stepURLDoc(t, u), 1, want)
				hs := definition.URLHostsForTest(u)
				if got := anyNonPublic(hs); got != tc.refuse {
					t.Errorf("urlHosts = %q; non-public %v, want %v", hs, got, tc.refuse)
				}
			})
		}
	}
}

// urlHosts reads the one host net/http dials, wherever the running
// toolchain's url.Parse accepts the URL.
func TestURLHostParity(t *testing.T) {
	plain := map[string]bool{
		"http://localhost": true, "http://127.0.0.1": true, "http://[::1]": true, "http://example.com": true,
		"http://api.localhost:8080/x": true, "http://10.0.0.1": true, "http://[fe80::1]": true,
		"http://169.254.169.254/latest/meta-data/": true, "http://:8080/": true,
	}
	compared := 0
	for _, u := range append(append([]string{}, nonPublicHostRefused...), nonPublicHostAccepted...) {
		if strings.Contains(u, "${") {
			continue
		}
		pu, err := requestURL(u)
		if err != nil {
			if plain[u] {
				t.Errorf("http.NewRequest(%q): %v", u, err)
			}
			continue
		}
		if pu.Host == "" || !dialableHost(pu.Hostname()) {
			continue
		}
		compared++
		hs := definition.URLHostsForTest(u)
		if len(hs) != 1 || hs[0] != pu.Hostname() {
			t.Errorf("urlHosts(%q) = %q; net/http reads %q", u, hs, pu.Hostname())
			continue
		}
		if a, b := definition.IsNonPublicHostForTest(hs[0]), definition.IsNonPublicHostForTest(pu.Hostname()); a != b {
			t.Errorf("%q: isNonPublicHost(%q) = %v, isNonPublicHost(%q) = %v", u, hs[0], a, pu.Hostname(), b)
		}
	}
	if compared < len(plain) {
		t.Fatalf("compared %d URLs, want at least %d", compared, len(plain))
	}
}

// An empty authority, with or without a ':', reads as no host.
func TestURLHostEmptyAuthority(t *testing.T) {
	for _, u := range []string{"http:///x", "http://?q", "https://#f", "http://:/", "http://u@/"} {
		if hs := definition.URLHostsForTest(u); len(hs) != 1 || hs[0] != "" {
			t.Errorf("urlHosts(%q) = %q, want no host", u, hs)
		}
	}
}

// requestURL is u as http.NewRequest hands it to the transport: as
// url.Parse reads it, less the ':' of an empty port.
func requestURL(u string) (*url.URL, error) {
	req, err := http.NewRequest(http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	return req.URL, nil
}

// dialableHost reports whether net/http can dial h, a URL.Hostname: older
// url.Parse leaves a '[' or ']' in some hosts it accepts, which
// net.SplitHostPort then rejects, so there is no host to compare.
func dialableHost(h string) bool {
	return !strings.ContainsAny(h, "[]")
}

// A relative step takes base_url's host, so a local base_url is reported
// once, at base_url, whatever the number of relative steps. A templated
// base_url is not read.
func TestCloudProblemsNonPublicBaseOnce(t *testing.T) {
	steps := `{"name": "a", "request": {"method": "GET", "url": "/a"}},
		{"name": "b", "request": {"method": "GET", "url": "/b"}},
		{"name": "c", "request": {"method": "GET", "url": "/c"}},
		{"name": "d", "request": {"method": "GET", "url": "https://x.test/z"}}`
	wantCloudProblems(t, cloudStepsDoc(`{"base_url": "http://localhost:8080"}`, steps), 1, []definition.Problem{
		{Path: "target.base_url", Message: cloudNonPublicHost},
	})
	wantCloudProblems(t, cloudStepsDoc(`{"base_url": "${env.BASE}"}`, steps), 1, nil)
}

// The host refusals come after every other refusal: base_url, then
// target.url, then the steps.
func TestCloudProblemsNonPublicOrder(t *testing.T) {
	data := []byte(`{"schema_version": "2.0", "name": "t", "virtual_users": 1, "duration": "1s",
		"tls": {"client_cert": "c.pem", "client_key": "k.pem"},
		"target": {"base_url": "http://localhost", "url": "http://127.0.0.1/"},
		"scenarios": [
			{"name": "setup", "run_once": true, "steps": [{"name": "a", "request": {"method": "GET", "url": "/s"}}]},
			{"name": "load", "steps": [
				{"name": "raw", "request": {"method": "POST", "url": "https://x.test/r", "body_base64": "AAAA"}},
				{"name": "local", "request": {"method": "GET", "url": "http://[::1]/l"}}]},
			{"name": "cleanup", "teardown": true, "steps": [{"name": "a", "request": {"method": "GET", "url": "/t"}}]}]}`)
	wantCloudProblems(t, data, 2, []definition.Problem{
		{Path: "tls.client_cert", Message: cloudPEMPath},
		{Path: "tls.client_key", Message: cloudPEMPath},
		{Path: "scenarios[1].steps[0].request.body_base64", Message: cloudBinary},
		{Path: "scenarios[0].run_once", Message: cloudRunOnce},
		{Path: "scenarios[2].teardown", Message: cloudTeardown},
		{Path: "target.base_url", Message: cloudNonPublicHost},
		{Path: "target.url", Message: cloudNonPublicHost},
		{Path: "scenarios[1].steps[1].request.url", Message: cloudNonPublicHost},
	})
}

// The problem never repeats the URL, its userinfo or its path.
func TestCloudProblemsNonPublicNoEcho(t *testing.T) {
	data := stepURLDoc(t, "http://SENTINELUSER:SENTINELPASS@localhost/SENTINELPATH")
	got := definition.CloudProblems(mustParse(t, data), 1)
	if len(got) != 1 {
		t.Fatalf("CloudProblems =\n%s\nwant one problem", cloudProblemLines(got))
	}
	for _, p := range got {
		if s := p.String(); strings.Contains(s, "SENTINEL") || strings.Contains(s, "localhost/") {
			t.Errorf("the problem echoes the URL: %s", s)
		}
	}
}

// v1 has no host refusal: base_url is v2-only, so the hosts sit in
// target.url and in an absolute step URL, and the v1 golden and perf
// fixtures, which target the local machine, stay clean.
func TestCloudProblemsNonPublicV1(t *testing.T) {
	for _, version := range []string{``, `"schema_version": 1, `, `"schema_version": "1", `} {
		for _, host := range []string{"localhost", "127.0.0.1", "[::1]", "10.0.0.1", "169.254.169.254"} {
			data := []byte(`{` + version + `"name": "t", "virtual_users": 1, "duration": "1s",
				"target": {"url": "http://` + host + `:8080"},
				"scenarios": [{"name": "s", "steps": [{"name": "a", "request": {"method": "GET",
					"url": "http://` + host + `/a"}}]}]}`)
			d := mustParse(t, data)
			if !d.IsV1() {
				t.Fatalf("%q: not v1", version)
			}
			for _, n := range []int{0, 1, 2} {
				if got := definition.CloudProblems(d, n); got != nil {
					t.Errorf("%q %s: CloudProblems(v1, %d) =\n%s\nwant nil", version, host, n, cloudProblemLines(got))
				}
			}
		}
	}
	for _, f := range []string{
		"../testdata/v1/golden/checkout_json.json", "../testdata/v1/golden/checkout_text.json",
		"../testdata/v1/perf/500vu.json", "../testdata/v1/perf/2000vu.json",
	} {
		d := mustParse(t, readFile(t, f))
		if !d.IsV1() {
			t.Fatalf("%s: not v1", f)
		}
		if got := definition.CloudProblems(d, 1); got != nil {
			t.Errorf("%s: CloudProblems =\n%s\nwant nil", f, cloudProblemLines(got))
		}
	}
}

// A templated port leaves the env reference to MissingEnvProblems and the
// local host to CloudProblems.
func TestCloudProblemsNonPublicEnvPort(t *testing.T) {
	data := cloudStepsDoc(`{"base_url": "http://localhost:${env.P}"}`,
		`{"name": "a", "request": {"method": "GET", "url": "/a"}}`)
	wantMissingEnv(t, data, nil, []definition.Problem{missingEnv("target.base_url", "${env.P}")})
	wantCloudProblems(t, data, 1, []definition.Problem{{Path: "target.base_url", Message: cloudNonPublicHost}})
}

// A port of reference text alone, rendered empty, dials the literal host
// before it, which the rows refuse.
func TestURLHostsEmptyPortReference(t *testing.T) {
	empty := strings.NewReplacer("${env.P}", "", "${env.Q}", "", "${env.U}", "")
	compared := 0
	for _, u := range nonPublicHostRefused {
		if !strings.Contains(u, "::${env.P}") && !strings.Contains(u, ":80:${env.P}") {
			continue
		}
		pu, err := requestURL(empty.Replace(u))
		if err != nil {
			continue
		}
		compared++
		if !definition.IsNonPublicHostForTest(pu.Hostname()) {
			t.Errorf("%q rendered empty dials %q, which is public", u, pu.Hostname())
		}
	}
	if compared < 6 {
		t.Fatalf("compared %d URLs, want at least 6", compared)
	}
}

// The empty-port reading applies at base_url and target.url too.
func TestCloudProblemsNonPublicEmptyPortTarget(t *testing.T) {
	data := cloudStepsDoc(`{"base_url": "http://169.254.169.254::${env.P}", "url": "http://::${env.P}/"}`,
		`{"name": "a", "request": {"method": "GET", "url": "/a"}}`)
	wantCloudProblems(t, data, 1, []definition.Problem{
		{Path: "target.base_url", Message: cloudNonPublicHost},
		{Path: "target.url", Message: cloudNonPublicHost},
	})
}

// anyNonPublic reports whether any of hs is non-public.
func anyNonPublic(hs []string) bool {
	for _, h := range hs {
		if definition.IsNonPublicHostForTest(h) {
			return true
		}
	}
	return false
}

// The fixtures: one host refused at every position, and public lookalikes.
func TestCloudProblemsNonPublicFixtures(t *testing.T) {
	refused := func(path string) definition.Problem {
		return definition.Problem{Path: path, Message: cloudNonPublicHost}
	}
	for _, tc := range []struct {
		file string
		want []definition.Problem
	}{
		{"cloud_nonpublic_hosts.json", []definition.Problem{
			refused("target.base_url"),
			refused("target.url"),
			refused("scenarios[0].steps[1].request.url"),
			refused("scenarios[0].steps[2].steps[0].request.url"),
			refused("scenarios[1].steps[0].request.url"),
			refused("scenarios[1].steps[1].request.url"),
			refused("scenarios[1].steps[2].request.url"),
		}},
		{"cloud_nonpublic_lookalikes.json", nil},
	} {
		t.Run(tc.file, func(t *testing.T) {
			wantCloudProblems(t, readFile(t, "../testdata/v2/valid/"+tc.file), 1, tc.want)
		})
	}
}

// Parse does not read templates in target.url, so one that ScanTemplate
// cannot read there does not hide a literal host before it.
func TestCloudProblemsNonPublicTargetURLBadTemplate(t *testing.T) {
	step := `{"name": "a", "request": {"method": "GET", "url": "https://x.test/a"}}`
	for _, tc := range []struct {
		url    string
		refuse bool
	}{
		{`http://169.254.169.254/${expr:`, true},
		{`http://localhost/${expr: 'x}`, true},
		{`http://10.0.0.1/${expr: }`, true},
		{`http://127.0.0.1/?q=${expr: "x}`, true},
		{`http://[::1]/${expr: a /* b */}`, true},
		{`http://localhost/${expr: 1}/${expr:`, true},
		{`http://example.com/${expr:`, false},
		{`http://${expr: 'localhost/`, false},
		{`http://${expr: @localhost/`, true},
	} {
		t.Run(tc.url, func(t *testing.T) {
			q, err := json.Marshal(tc.url)
			if err != nil {
				t.Fatal(err)
			}
			var want []definition.Problem
			if tc.refuse {
				want = []definition.Problem{{Path: "target.url", Message: cloudNonPublicHost}}
			}
			wantCloudProblems(t, cloudStepsDoc(`{"url": `+string(q)+`}`, step), 1, want)
		})
	}
}

// Known gap: non-ASCII characters are not mapped to ASCII, though net/http
// maps this host to 127.0.0.1 before dialing.
func TestCloudProblemsNonPublicUnicodeHostNotRead(t *testing.T) {
	wantCloudProblems(t, stepURLDoc(t, "http://１２７.０.０.１/"), 1, nil)
}
