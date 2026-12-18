// Package whodis lets a server describe itself to the tools that deploy it, such as a service manager
// that writes its systemd unit or a configurator that writes its reverse-proxy (Caddy) site. A server
// answers `<binary> whodis` with one JSON object on stdout and exits; a tool reads it and fills in its own
// config from it.
//
// # The format
//
// Version 1 of the answer, as given by "cinema", an example service (a made-up media server):
//
//	{
//	  "whodis": 1,                       // format version
//	  "name": "cinema",                  // the binary's name; also the unit's and the site's
//	  "description": "Cinema media server",
//	  "args": [],                        // arguments after the binary in ExecStart=
//	  "port": 10000,                     // null until the first start has picked one
//	  "health_path": "/health",          // GET answers 200 when the server is up
//	  "config_path": "~/.config/cinema/config.json",
//	  "port_file": "~/.local/state/cinema/port",
//	  "data_dir": "/srv/services/cinema", // null when it keeps no data; the server creates it
//	  "env_file": null,                  // its secrets file, e.g. "~/.secrets/cinema.env"; null when it has none
//	  "proxy": {"https": true, "password": true, "redirect_root": ""}
//	}
//
// "proxy" holds suggestions for the reverse-proxy site in front of the server: HTTPS (Caddy's local CA),
// Password (the site imports a shared `(auth)` snippet) and a redirect for exactly "/". [Info] is this
// object in Go; [Info.Write] prints it and [Parse] reads it.
//
// # The server's side
//
// A server listens on 127.0.0.1 only, on a port from 10000–20000 claimed on its first start and kept in
// its port file ([Listen]). It answers GET /health with 200 ([Health]). Its config lives in
// ~/.config/<name>/config.json and its port in ~/.local/state/<name>/port ([ConfigFile], [PortFile]), its
// secrets in ~/.secrets/<name>.env. It creates the directories it uses (data dir included) when it starts,
// and uses absolute paths only. Behind the proxy it reads the client's address and scheme with [ClientIP]
// and [Scheme], and can refuse foreign Host headers with [AllowedHost].
//
// Answering `whodis` only reads: it creates no directory, claims no port, and finishes well within
// [Timeout].
//
// # The tool's side
//
// A tool runs [Query] on a binary, which runs it only if the file contains the word "whodis" ([Supports]),
// so an unrelated program is never started with an argument it doesn't know. [Cache] remembers answers
// until the binary, its config file or its port file changes. [Info.ExecStart], [Info.Upstream] and
// [Info.HealthURL] turn an answer into the values a systemd unit or proxy site needs.
package whodis

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

////////////////////////////////////////////////////////////////////////////////
// Info: the answer to `whodis`
////////////////////////////////////////////////////////////////////////////////

// Command is the subcommand a server describes itself with. Tools run only binaries that contain it.
const Command = "whodis"

// Version is the format version this package writes and reads.
const Version = 1

// HealthPath is where every server answers GET with 200.
const HealthPath = "/health"

// ErrUnsupported means a binary doesn't have a `whodis` subcommand, or its answer isn't one.
var ErrUnsupported = errors.New("no " + Command + " command")

// Info is the answer to `<binary> whodis`.
type Info struct {
	// Version is the format version (the "whodis" key); 1 or more.
	Version     int      `json:"whodis"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Args        []string `json:"args"`
	// Port is nil until the server's first start picks one.
	Port       *int   `json:"port"`
	HealthPath string `json:"health_path"`
	// ConfigPath and PortFile may start with "~/". Tools ask again when either file changes.
	ConfigPath string  `json:"config_path"`
	PortFile   string  `json:"port_file"`
	DataDir    *string `json:"data_dir"`
	EnvFile    *string `json:"env_file"`
	Proxy      Proxy   `json:"proxy"`
}

// Proxy holds suggested values for the reverse-proxy site in front of the server.
type Proxy struct {
	HTTPS bool `json:"https"`
	// Password makes the site import the shared (auth) snippet, so the proxy asks for a password.
	Password     bool   `json:"password"`
	RedirectRoot string `json:"redirect_root"`
}

// Write prints i as the answer to `whodis`, with Version filled in. Every key is written, even empty ones,
// so tools see null rather than a missing field.
func (i Info) Write(w io.Writer) error {
	i.Version = Version
	if i.Args == nil {
		i.Args = []string{}
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(i)
}

// Parse reads `whodis` output. Anything that isn't an answer of version 1 or later is ErrUnsupported.
func Parse(out []byte) (*Info, error) {
	var i Info
	if err := json.Unmarshal(out, &i); err != nil || i.Version < 1 {
		return nil, ErrUnsupported
	}
	return &i, nil
}

// HealthURL is the health check on this machine ("" before a port is assigned). It names 127.0.0.1, never
// localhost, which may resolve to ::1 first while servers listen on 127.0.0.1 only.
func (i *Info) HealthURL() string {
	if i.Port == nil || *i.Port <= 0 {
		return ""
	}
	path := i.HealthPath
	if path == "" {
		path = "/"
	} else if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return fmt.Sprintf("http://127.0.0.1:%d%s", *i.Port, path)
}

// Upstream is where a reverse proxy sends requests: 127.0.0.1:<port> ("" before a port is assigned).
func (i *Info) Upstream() string {
	if i.Port == nil || *i.Port <= 0 {
		return ""
	}
	return fmt.Sprintf("127.0.0.1:%d", *i.Port)
}

// ExecStart is the binary followed by the server's arguments, quoted for systemd where needed.
func (i *Info) ExecStart(bin string) string {
	parts := []string{quote(bin)}
	for _, a := range i.Args {
		parts = append(parts, quote(a))
	}
	return strings.Join(parts, " ")
}

// quote wraps s in double quotes, escaping \ and ", when it is empty or contains whitespace or quotes.
func quote(s string) string {
	if s != "" && !strings.ContainsAny(s, " \t\"'\\") {
		return s
	}
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

////////////////////////////////////////////////////////////////////////////////
// Query: asking a binary about itself
////////////////////////////////////////////////////////////////////////////////

// Timeout bounds how long a binary may take to answer.
const Timeout = 3 * time.Second

// marker is what a binary that has the subcommand contains: the command's name. It has to be a rare word:
// every Bun or Node binary carries the MIME type "…-service-information", for instance. A binary that
// contains it by chance is run once, fails or prints something else, and is left alone.
var marker = []byte(Command)

// Query runs `bin whodis` and parses its answer. It returns ErrUnsupported for binaries without the
// subcommand.
func Query(bin string) (*Info, error) {
	if !Supports(bin) {
		return nil, ErrUnsupported
	}
	ctx, cancel := context.WithTimeout(context.Background(), Timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, Command).Output()
	if ctx.Err() != nil {
		return nil, fmt.Errorf("%s %s: no answer within %s", bin, Command, Timeout)
	}
	if err != nil {
		return nil, ErrUnsupported // e.g. "unknown command": the marker was a coincidence
	}
	return Parse(out)
}

// Supports tells whether bin looks like it has a `whodis` subcommand, by looking for its name in the file.
// Binaries without it are never run, so picking an unrelated program can't start it with an argument it
// doesn't know.
func Supports(bin string) bool {
	f, err := os.Open(bin)
	if err != nil {
		return false
	}
	defer f.Close()
	// Read in chunks, carrying the last len(marker)-1 bytes over so a marker split between two chunks
	// is still found.
	const chunk = 1 << 20
	keep := len(marker) - 1
	buf := make([]byte, keep+chunk)
	carry := 0
	for {
		n, err := io.ReadFull(f, buf[carry:])
		data := buf[:carry+n]
		if bytes.Contains(data, marker) {
			return true
		}
		if err != nil { // EOF or a short last read
			return false
		}
		carry = copy(buf, data[max(0, len(data)-keep):])
	}
}

////////////////////////////////////////////////////////////////////////////////
// Cache: remembered answers
////////////////////////////////////////////////////////////////////////////////

// Cache remembers binaries' answers, so lists drawn again and again run each binary once. An answer holds
// while the binary is unchanged (size and modification time) and while the server's config file and port
// file are: the port a server picks on its first start is written to the port file. A binary that didn't
// answer in time is asked again. The zero value is ready to use; a nil Cache doesn't cache.
type Cache struct {
	mu sync.Mutex
	m  map[string]cached // by the binary's path, symlinks resolved
}

// cached is one remembered answer and what it depends on.
type cached struct {
	size, mod int64    // the binary's size and mtime (ns)
	files     [2]int64 // the config and port files' mtimes (ns; 0 for a missing one)
	info      *Info
	err       error
}

// Query is the package's Query with the answer remembered.
func (c *Cache) Query(bin string) (*Info, error) {
	if c == nil {
		return Query(bin)
	}
	path, fi, err := resolve(bin)
	if err != nil {
		return nil, ErrUnsupported
	}
	if e, ok := c.lookup(path, fi); ok {
		return e.info, e.err
	}
	info, err := Query(bin)
	if err != nil && !errors.Is(err, ErrUnsupported) {
		return nil, err // no answer in time: ask again next time
	}
	e := cached{size: fi.Size(), mod: fi.ModTime().UnixNano(), info: info, err: err}
	if info != nil {
		e.files = filesMod(info)
	}
	c.mu.Lock()
	if c.m == nil {
		c.m = map[string]cached{}
	}
	c.m[path] = e
	c.mu.Unlock()
	return info, err
}

// Peek is what the Cache already knows about bin, without running it (ok false when it would have to).
func (c *Cache) Peek(bin string) (info *Info, ok bool) {
	if c == nil {
		return nil, false
	}
	path, fi, err := resolve(bin)
	if err != nil {
		return nil, false
	}
	e, ok := c.lookup(path, fi)
	return e.info, ok
}

// lookup is the remembered answer for path, if it still holds.
func (c *Cache) lookup(path string, fi os.FileInfo) (cached, bool) {
	c.mu.Lock()
	e, ok := c.m[path]
	c.mu.Unlock()
	if !ok || e.size != fi.Size() || e.mod != fi.ModTime().UnixNano() ||
		(e.info != nil && e.files != filesMod(e.info)) {
		return cached{}, false
	}
	return e, true
}

// resolve is bin's path with symlinks resolved, the cache's key, and that file's info.
func resolve(bin string) (string, os.FileInfo, error) {
	path, err := filepath.EvalSymlinks(bin)
	if err != nil {
		return "", nil, err
	}
	fi, err := os.Stat(path)
	if err != nil {
		return "", nil, err
	}
	return path, fi, nil
}

// filesMod is the modification times of a server's config and port files (0 for one it doesn't name or
// that doesn't exist yet).
func filesMod(i *Info) (mod [2]int64) {
	for n, p := range []string{i.ConfigPath, i.PortFile} {
		if p == "" {
			continue
		}
		if fi, err := os.Stat(ExpandTilde(p)); err == nil {
			mod[n] = fi.ModTime().UnixNano()
		}
	}
	return mod
}

////////////////////////////////////////////////////////////////////////////////
// Port: claiming and keeping a port
////////////////////////////////////////////////////////////////////////////////

// The range a server's first start probes for a free port. It sits below Linux's ephemeral range
// (32768–60999), so outgoing connections never take these ports.
const (
	PortFirst = 10000
	PortLast  = 20000
)

// Listen opens the server's listener on 127.0.0.1. With a port saved in the port file it listens there,
// and a busy port is an error, never a silent move: the reverse proxy points at that port. Without one it
// claims a free port ([ClaimPort]).
func Listen(portFile string) (net.Listener, error) {
	p, err := ReadPort(portFile)
	if err != nil {
		return nil, err
	}
	if p == 0 {
		return ClaimPort(portFile)
	}
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p)))
	if err != nil {
		return nil, BusyError(p, portFile, err)
	}
	return ln, nil
}

// BusyError is the error for a saved port that can't be listened on.
func BusyError(port int, portFile string, err error) error {
	return fmt.Errorf("can't listen on port %d, saved in %s (%w): free the port, or delete that file to pick a new one and update the Caddy site", port, portFile, err)
}

// ClaimPort listens on the first free port of 127.0.0.1:PortFirst…PortLast and saves it in the port
// file. It keeps the listener open, so no other program can take the port between the pick and the serve,
// and two servers starting together can't pick the same one.
func ClaimPort(portFile string) (net.Listener, error) {
	return claimPort(portFile, PortFirst, PortLast)
}

// claimPort is ClaimPort over the range first…last.
func claimPort(portFile string, first, last int) (net.Listener, error) {
	for p := first; p <= last; p++ {
		ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(p)))
		if err != nil {
			continue
		}
		if err := writePort(portFile, p); err != nil {
			ln.Close()
			return nil, err
		}
		return ln, nil
	}
	return nil, fmt.Errorf("no free port between %d and %d on 127.0.0.1", first, last)
}

// ReadPort is the port saved in the port file (0 when there is no file yet).
func ReadPort(path string) (int, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	p, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || p < 1 || p > 65535 {
		return 0, fmt.Errorf("%s: %q is not a port", path, strings.TrimSpace(string(b)))
	}
	return p, nil
}

// writePort replaces the port file in one step (written beside it, then renamed), so a reader never sees
// half of it.
func writePort(path string, port int) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".port.*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // a no-op once renamed
	if _, err := tmp.WriteString(strconv.Itoa(port) + "\n"); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

////////////////////////////////////////////////////////////////////////////////
// Paths: config file, port file and ~
////////////////////////////////////////////////////////////////////////////////

// ConfigFile is a server's config: $XDG_CONFIG_HOME/<name>/config.json (~/.config/<name>/config.json).
func ConfigFile(name string) (string, error) {
	d, err := xdgDir("XDG_CONFIG_HOME", ".config")
	if err != nil {
		return "", err
	}
	return filepath.Join(d, name, "config.json"), nil
}

// PortFile is where a server keeps its port: $XDG_STATE_HOME/<name>/port (~/.local/state/<name>/port). It
// is state, not config, so replacing the config can't move the port.
func PortFile(name string) (string, error) {
	d, err := xdgDir("XDG_STATE_HOME", ".local/state")
	if err != nil {
		return "", err
	}
	return filepath.Join(d, name, "port"), nil
}

// xdgDir is $env when it is an absolute path, else ~/fallback.
func xdgDir(env, fallback string) (string, error) {
	if v := os.Getenv(env); v != "" && filepath.IsAbs(v) {
		return v, nil
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", errors.New("can't find the home directory")
	}
	return filepath.Join(home, fallback), nil
}

// Tilde abbreviates a path under the home directory with "~".
func Tilde(p string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	if p == home {
		return "~"
	}
	if rest, ok := strings.CutPrefix(p, home+string(filepath.Separator)); ok {
		return "~/" + rest
	}
	return p
}

// ExpandTilde turns a leading "~" or "~/" into the home directory.
func ExpandTilde(p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[1:])
		}
	}
	return p
}

////////////////////////////////////////////////////////////////////////////////
// HTTP: health check and requests through the reverse proxy
////////////////////////////////////////////////////////////////////////////////

// Health answers GET /health with 200 and "ok". Mount it outside any login: health checks run on
// 127.0.0.1, where the proxy's password is not in the way.
func Health(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		w.Write([]byte("ok\n"))
	}
}

// AllowedHost tells whether a server listening on 127.0.0.1 should answer a request for this Host header:
// localhost, *.localhost, a loopback IP, or a name under home.arpa (the names the proxy serves the sites
// at). Any other name means a page whose own domain resolves to this machine (DNS rebinding), so the
// request is refused. home.arpa is reserved for local networks (RFC 8375): no outside domain can be under
// it.
func AllowedHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.ToLower(strings.Trim(host, "[]")), ".")
	for _, name := range []string{"localhost", "home.arpa"} {
		if host == name || strings.HasSuffix(host, "."+name) {
			return true
		}
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// ClientIP is the address of the client behind the reverse proxy: the last X-Forwarded-For entry (the one
// the proxy added) when the request came from 127.0.0.1, else the connection's own address.
func ClientIP(r *http.Request) string {
	if fromProxy(r) {
		if xff := r.Header.Values("X-Forwarded-For"); len(xff) > 0 {
			parts := strings.Split(xff[len(xff)-1], ",")
			if ip := strings.TrimSpace(parts[len(parts)-1]); ip != "" {
				return ip
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// Scheme is "https" or "http" as the client used it: X-Forwarded-Proto when the request came from
// 127.0.0.1, else the connection's own.
func Scheme(r *http.Request) string {
	if fromProxy(r) {
		switch p := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto"))); p {
		case "http", "https":
			return p
		}
	}
	if r.TLS != nil {
		return "https"
	}
	return "http"
}

// fromProxy tells whether r came from this machine, where the reverse proxy runs. Forwarded headers are
// trusted only then: anyone else could set them.
func fromProxy(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
