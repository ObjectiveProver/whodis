package whodis

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

////////////////////////////////////////////////////////////////////////////////
// Info
////////////////////////////////////////////////////////////////////////////////

func TestWriteThenParse(t *testing.T) {
	port, dir := 10003, "/srv/services/app"
	var b bytes.Buffer
	err := Info{Name: "app", Description: "An app", Port: &port, HealthPath: HealthPath, ConfigPath: "~/.config/app/config.json",
		PortFile: "~/.local/state/app/port", DataDir: &dir, Proxy: Proxy{HTTPS: true, Password: true}}.Write(&b)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(b.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	// Every key is there, even empty ones: tools see null, not a missing field.
	for _, k := range []string{"whodis", "name", "description", "args", "port", "health_path", "config_path", "port_file", "data_dir", "env_file", "proxy"} {
		if _, ok := raw[k]; !ok {
			t.Errorf("no %q in %s", k, b.String())
		}
	}
	if raw["env_file"] != nil || raw["whodis"] != float64(Version) {
		t.Errorf("answer = %s", b.String())
	}
	if args, ok := raw["args"].([]any); !ok || len(args) != 0 {
		t.Errorf("args = %#v, want []", raw["args"])
	}
	i, err := Parse(b.Bytes())
	if err != nil || i.Name != "app" || *i.Port != port || *i.DataDir != dir || !i.Proxy.Password || i.EnvFile != nil {
		t.Fatalf("Parse = %+v, %v", i, err)
	}
	if u := i.HealthURL(); u != "http://127.0.0.1:10003/health" {
		t.Errorf("HealthURL = %q", u)
	}
	if u := i.Upstream(); u != "127.0.0.1:10003" {
		t.Errorf("Upstream = %q", u)
	}
}

func TestNoPortYet(t *testing.T) {
	i, err := Parse([]byte(`{"whodis": 1, "port": null, "health_path": "/health"}`))
	if err != nil || i.Port != nil || i.HealthURL() != "" || i.Upstream() != "" {
		t.Errorf("info = %+v, %v; want no port, no health URL, no upstream", i, err)
	}
}

func TestParseRejectsOtherJSON(t *testing.T) {
	for _, s := range []string{"hello", `{"service_info": 1}`, `{"server_info": 1}`, `{"proxy_info": 1}`, `{"whodis": 0}`} {
		if _, err := Parse([]byte(s)); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%s: err = %v", s, err)
		}
	}
}

func TestExecStart(t *testing.T) {
	i := Info{Args: []string{"serve", "--dir", "/my files", `a"b`}}
	if e := i.ExecStart("/home/me/.local/bin/app"); e != `/home/me/.local/bin/app serve --dir "/my files" "a\"b"` {
		t.Errorf("ExecStart = %q", e)
	}
}

////////////////////////////////////////////////////////////////////////////////
// Query
////////////////////////////////////////////////////////////////////////////////

// script writes an executable shell script and returns its path.
func script(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "app")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

const answer = `{"whodis": 1, "name": "app", "description": "An app", "args": ["serve"],
"port": 10003, "health_path": "/health", "config_path": "~/.config/app/config.json",
"port_file": "~/.local/state/app/port", "data_dir": "/srv/services/app", "env_file": null,
"proxy": {"https": true, "password": true, "redirect_root": "/web/"}}`

func TestQuery(t *testing.T) {
	bin := script(t, `[ "$1" = whodis ] && cat <<'J'
`+answer+`
J
`)
	i, err := Query(bin)
	if err != nil {
		t.Fatal(err)
	}
	if i.Description != "An app" || *i.DataDir != "/srv/services/app" || !i.Proxy.Password || i.Proxy.RedirectRoot != "/web/" {
		t.Errorf("info = %+v", i)
	}
}

// A program that never mentions whodis is not run at all, nor is one that only contains look-alikes: other
// command names and their JSON keys, or the MIME type every Bun or Node binary carries.
func TestUnrelatedBinaryIsNotRun(t *testing.T) {
	for _, body := range []string{
		"",
		"# service-info service_info\n",
		"# server-info server_info proxy-info proxy_info\n",
		"# application/vnd.3gpp-v2x-local-service-information\n",
	} {
		ran := filepath.Join(t.TempDir(), "ran")
		bin := script(t, body+"touch "+ran+"\n")
		if _, err := Query(bin); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%q: err = %v, want ErrUnsupported", body, err)
		}
		if _, err := os.Stat(ran); err == nil {
			t.Errorf("%q: the binary was run", body)
		}
	}
}

// One that mentions it but fails or prints something else isn't a server with the command.
func TestFailingOrBadAnswer(t *testing.T) {
	for _, body := range []string{"# whodis\nexit 2\n", "# whodis\necho hello\n", "# whodis\necho '{\"service_info\": 1}'\n"} {
		if _, err := Query(script(t, body)); !errors.Is(err, ErrUnsupported) {
			t.Errorf("%q: err = %v, want ErrUnsupported", body, err)
		}
	}
}

// The marker is found across the boundary between two read chunks.
func TestSupportsAcrossChunks(t *testing.T) {
	p := filepath.Join(t.TempDir(), "big")
	data := make([]byte, 1<<20+20)
	copy(data[1<<20-5:], "whodis")
	os.WriteFile(p, data, 0o755)
	if !Supports(p) {
		t.Error("marker split across chunks not found")
	}
	os.WriteFile(p, make([]byte, 3<<20), 0o755)
	if Supports(p) || Supports(filepath.Join(t.TempDir(), "missing")) {
		t.Error("found a marker that isn't there")
	}
}

////////////////////////////////////////////////////////////////////////////////
// Cache
////////////////////////////////////////////////////////////////////////////////

// The cache runs a binary once, and again when the binary, its config file or its port file changes.
func TestCache(t *testing.T) {
	dir := t.TempDir()
	cfg, port, count := filepath.Join(dir, "config.json"), filepath.Join(dir, "port"), filepath.Join(dir, "count")
	bin := script(t, `echo x >> `+count+`
[ "$1" = whodis ] && echo '{"whodis": 1, "config_path": "`+cfg+`", "port_file": "`+port+`"}'
`)
	runs := func() int { b, _ := os.ReadFile(count); return strings.Count(string(b), "x") }
	var c Cache
	if _, ok := c.Peek(bin); ok {
		t.Error("Peek knows a binary never asked")
	}
	for range 3 {
		if i, err := c.Query(bin); err != nil || i.ConfigPath != cfg {
			t.Fatalf("Query = %+v, %v", i, err)
		}
	}
	if i, ok := c.Peek(bin); !ok || i == nil || runs() != 1 {
		t.Errorf("Peek = %v, %v after %d runs, want the answer after 1", i, ok, runs())
	}
	// The server's first start writes its port: ask again.
	os.WriteFile(port, []byte("10000\n"), 0o644)
	if _, ok := c.Peek(bin); ok {
		t.Error("Peek still holds after the port file appeared")
	}
	c.Query(bin)
	c.Query(bin)
	if runs() != 2 {
		t.Errorf("%d runs, want 2", runs())
	}
	// The config was replaced (data_dir may have changed).
	os.WriteFile(cfg, []byte("{}"), 0o644)
	c.Query(bin)
	if runs() != 3 {
		t.Errorf("%d runs, want 3", runs())
	}
	// Redeployed.
	os.WriteFile(bin, append(must(os.ReadFile(bin)), '\n'), 0o755)
	c.Query(bin)
	if runs() != 4 {
		t.Errorf("%d runs, want 4", runs())
	}
	// An unrelated binary isn't run, and that is remembered too.
	other := script(t, "exit 0\n")
	if _, err := c.Query(other); !errors.Is(err, ErrUnsupported) {
		t.Errorf("err = %v", err)
	}
	if i, ok := c.Peek(other); !ok || i != nil {
		t.Errorf("Peek(other) = %v, %v; want known unsupported", i, ok)
	}
	var nilCache *Cache
	if _, err := nilCache.Query(bin); err != nil {
		t.Errorf("nil cache: %v", err)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

////////////////////////////////////////////////////////////////////////////////
// Port
////////////////////////////////////////////////////////////////////////////////

func TestReadPort(t *testing.T) {
	file := filepath.Join(t.TempDir(), "port")
	if p, err := ReadPort(file); p != 0 || err != nil {
		t.Errorf("missing file: %d, %v", p, err)
	}
	os.WriteFile(file, []byte("12345\n"), 0o644)
	if p, err := ReadPort(file); p != 12345 || err != nil {
		t.Errorf("ReadPort = %d, %v", p, err)
	}
	for _, bad := range []string{"", "abc", "0", "70000", "127.0.0.1:10000"} {
		os.WriteFile(file, []byte(bad), 0o644)
		if _, err := ReadPort(file); err == nil || !strings.Contains(err.Error(), file) {
			t.Errorf("%q: err = %v, want one naming the file", bad, err)
		}
	}
}

// The first start skips busy ports, keeps the listener it got and saves its port; later starts listen on
// the saved port; a busy saved port is an error naming the file, never a silent move.
func TestClaimThenListen(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	first := busy.Addr().(*net.TCPAddr).Port
	file := filepath.Join(t.TempDir(), "state", "app", "port")

	ln, err := claimPort(file, first, first+50)
	if err != nil {
		t.Fatal(err)
	}
	got := ln.Addr().(*net.TCPAddr)
	if got.Port == first || !got.IP.IsLoopback() {
		t.Errorf("claimed %s, want a free loopback port after %d", got, first)
	}
	if p, _ := ReadPort(file); p != got.Port {
		t.Errorf("saved %d, listening on %d", p, got.Port)
	}
	if entries, _ := os.ReadDir(filepath.Dir(file)); len(entries) != 1 {
		t.Errorf("left %d files beside the port file", len(entries))
	}

	// Still held: a second Listen with the same file must fail and say which file to delete.
	if _, err := Listen(file); err == nil || !strings.Contains(err.Error(), file) || !strings.Contains(err.Error(), strconv.Itoa(got.Port)) {
		t.Errorf("Listen on a busy saved port: %v", err)
	}
	if p, _ := ReadPort(file); p != got.Port {
		t.Error("a busy saved port was replaced")
	}
	ln.Close()
	ln2, err := Listen(file)
	if err != nil {
		t.Fatal(err)
	}
	defer ln2.Close()
	if ln2.Addr().(*net.TCPAddr).Port != got.Port {
		t.Errorf("Listen = %s, want the saved port %d", ln2.Addr(), got.Port)
	}
}

func TestClaimNoFreePort(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	p := busy.Addr().(*net.TCPAddr).Port
	file := filepath.Join(t.TempDir(), "port")
	if _, err := claimPort(file, p, p); err == nil {
		t.Error("claimed a busy port")
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Error("wrote a port file without a port")
	}
}

////////////////////////////////////////////////////////////////////////////////
// Paths
////////////////////////////////////////////////////////////////////////////////

func TestPaths(t *testing.T) {
	t.Setenv("HOME", "/home/me")
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	if p, _ := ConfigFile("app"); p != "/home/me/.config/app/config.json" {
		t.Errorf("ConfigFile = %s", p)
	}
	if p, _ := PortFile("app"); p != "/home/me/.local/state/app/port" {
		t.Errorf("PortFile = %s", p)
	}
	t.Setenv("XDG_STATE_HOME", "/state")
	t.Setenv("XDG_CONFIG_HOME", "relative") // not absolute: ignored, as the XDG spec says
	if p, _ := PortFile("app"); p != "/state/app/port" {
		t.Errorf("PortFile with XDG_STATE_HOME = %s", p)
	}
	if p, _ := ConfigFile("app"); p != "/home/me/.config/app/config.json" {
		t.Errorf("ConfigFile with a relative XDG_CONFIG_HOME = %s", p)
	}
}

func TestTilde(t *testing.T) {
	t.Setenv("HOME", "/home/me")
	for in, want := range map[string]string{"/home/me/.config/x": "~/.config/x", "/home/me": "~", "/home/meow/x": "/home/meow/x", "/srv/x": "/srv/x"} {
		if got := Tilde(in); got != want {
			t.Errorf("Tilde(%q) = %q, want %q", in, got, want)
		}
	}
	if got := ExpandTilde("~/.local/state/x/port"); got != "/home/me/.local/state/x/port" || ExpandTilde("/a/~/b") != "/a/~/b" {
		t.Errorf("ExpandTilde = %q", got)
	}
	if !strings.HasPrefix(ExpandTilde("~"), "/home/me") {
		t.Error("ExpandTilde(~)")
	}
}

////////////////////////////////////////////////////////////////////////////////
// HTTP
////////////////////////////////////////////////////////////////////////////////

func TestHealth(t *testing.T) {
	for _, m := range []string{http.MethodGet, http.MethodHead} {
		w := httptest.NewRecorder()
		Health(w, httptest.NewRequest(m, HealthPath, nil))
		if w.Code != http.StatusOK || (m == http.MethodGet) != (w.Body.String() == "ok\n") {
			t.Errorf("%s: %d %q", m, w.Code, w.Body.String())
		}
	}
}

func TestAllowedHost(t *testing.T) {
	for host, want := range map[string]bool{
		"localhost": true, "localhost:10000": true, "app.localhost": true, "127.0.0.1:10000": true,
		"[::1]:10000": true, "127.0.0.2": true, "LOCALHOST.": true,
		// cinema is an example service name.
		"cinema.home.arpa": true, "Cinema.Home.Arpa:443": true, "a.b.home.arpa": true, "home.arpa": true,
		"evil.example": false, "home.arpa.evil.example": false, "evilhome.arpa": false, "notlocalhost": false,
		"192.168.0.3": false, "0.0.0.0": false, "": false,
	} {
		if got := AllowedHost(host); got != want {
			t.Errorf("AllowedHost(%q) = %v, want %v", host, got, want)
		}
	}
}

func TestForwardedHeadersOnlyFromLoopback(t *testing.T) {
	req := func(remote string, h map[string]string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/", nil)
		r.RemoteAddr = remote
		for k, v := range h {
			r.Header.Set(k, v)
		}
		return r
	}
	fwd := map[string]string{"X-Forwarded-For": "6.6.6.6, 192.168.0.20", "X-Forwarded-Proto": "https"}

	// The proxy on this machine: trust what it added (the last entry).
	r := req("127.0.0.1:50000", fwd)
	if ip, s := ClientIP(r), Scheme(r); ip != "192.168.0.20" || s != "https" {
		t.Errorf("from the proxy: %s %s", ip, s)
	}
	// Anyone else: the headers are theirs, so ignored.
	r = req("192.168.0.20:50000", fwd)
	if ip, s := ClientIP(r), Scheme(r); ip != "192.168.0.20" || s != "http" {
		t.Errorf("from the LAN: %s %s", ip, s)
	}
	// Loopback without forwarded headers (a local health check).
	r = req("127.0.0.1:50000", nil)
	if ip, s := ClientIP(r), Scheme(r); ip != "127.0.0.1" || s != "http" {
		t.Errorf("local: %s %s", ip, s)
	}
	r = req("127.0.0.1:50000", map[string]string{"X-Forwarded-Proto": "gopher"})
	r.TLS = &tls.ConnectionState{}
	if s := Scheme(r); s != "https" {
		t.Errorf("unknown proto over TLS: %s", s)
	}
}
