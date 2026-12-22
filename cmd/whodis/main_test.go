package main

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const good = `{"whodis": 1, "name": "app", "description": "An app", "args": ["serve"], "port": 1,
"health_path": "/health", "config_path": "~/.config/app/config.json", "port_file": "", "data_dir": null,
"env_file": null, "proxy": {"https": true, "password": true, "redirect_root": "/web/"}}`

// service writes a shell script called app that runs body, and returns its path.
func service(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "app")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n# whodis\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// answers is the body of a service that prints json.
func answers(json string) string { return "cat <<'J'\n" + json + "\nJ\n" }

func checked(args ...string) (code int, out string) {
	var b strings.Builder
	code = run(args, &b, &b)
	return code, b.String()
}

func TestGood(t *testing.T) {
	code, out := checked("check", service(t, `[ "$*" = whodis ] || exit 2`+"\n"+answers(good)))
	if code != 0 || strings.Contains(out, "FAIL") || strings.Contains(out, "warn") || !strings.Contains(out, "app follows the contract") {
		t.Errorf("exit %d\n%s", code, out)
	}
}

// A "pending" value is reported as not defined yet, not as wrong or absent.
func TestPending(t *testing.T) {
	json := strings.NewReplacer(`"port": 1`, `"port": "pending"`, `"env_file": null`, `"env_file": "pending"`).Replace(good)
	code, out := checked("check", service(t, answers(json)))
	if code != 0 || !strings.Contains(out, "wait  port: not defined yet") || !strings.Contains(out, "wait  env_file: not defined yet") ||
		!strings.Contains(out, "ok    data_dir: null\n") || !strings.Contains(out, "2 not defined yet") {
		t.Errorf("exit %d\n%s", code, out)
	}
}

// A null port before the first start is found even on a machine where the service already has a port.
func TestNullPortBeforeFirstStart(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	os.WriteFile(filepath.Join(home, "port"), []byte("1"), 0o644)
	body := `port=$(cat "$HOME/port" 2>/dev/null || echo null)` + "\ncat <<J\n" + strings.Replace(good, `"port": 1`, `"port": $port`, 1) + "\nJ\n"
	code, out := checked("check", service(t, body))
	if code != 1 || strings.Count(out, "FAIL") != 1 || !strings.Contains(out, "in an empty home: port: null must be an integer") {
		t.Errorf("exit %d\n%s", code, out)
	}
}

// Each change to the good answer breaks one rule, and only that one is reported.
func TestBadKeys(t *testing.T) {
	for _, c := range []struct{ old, new, want string }{
		{`"whodis": 1`, `"whodis": 2`, "whodis: 2; it must be 1"},
		{`"whodis": 1`, `"whodis": "1"`, `whodis: "1"; it must be 1`},
		{`"whodis": 1, `, ``, "whodis: missing"},
		{`"name": "app"`, `"name": "other"`, `file name, "app"`},
		{`"name": "app"`, `"name": "App.x"`, "lowercase letters"},
		{`"name": "app"`, `"name": null`, "name: null must be a string"},
		{`"An app"`, `"An\napp"`, "must be one line"},
		{`["serve"]`, `null`, "args: null must be an array"},
		{`["serve"]`, `["a", 1]`, "must hold only strings"},
		{`"port": 1,`, ``, "port: missing"},
		{`"port": 1`, `"port": 0`, "port: 0 must be"},
		{`"port": 1`, `"port": 70000`, "port: 70000 must be"},
		{`"port": 1`, `"port": "10000"`, `port: "10000" must be`},
		{`"port": 1`, `"port": 10000.0`, "port: 10000.0 must be"},
		{`"/health"`, `"health"`, "starting with /"},
		{`"~/.config/app/config.json"`, `"config.json"`, "config_path: "},
		{`"~/.config/app/config.json"`, `"/x/$HOME/c"`, "must not contain variables"},
		{`"~/.config/app/config.json"`, `null`, "config_path: null must be"},
		{`"port_file": ""`, `"port_file": null`, "port_file: null must be"},
		{`"data_dir": null`, `"data_dir": ""`, `data_dir: "" must be`},
		{`"env_file": null`, `"env_file": "/%h/x"`, "must not contain variables"},
		{`"port": 1`, `"port": null`, `port: null must be an integer`},
		{`"port": 1`, `"port": "auto"`, `port: "auto" must be an integer`},
		{`"~/.config/app/config.json"`, `"pending"`, `config_path: "pending" must be`},
		{`["serve"]`, `"pending"`, `args: "pending" must be`},
		{`"config_path": "~/.config/app/config.json", "port_file": "", "data_dir": null`,
			`"config_path": "", "port_file": "", "data_dir": "pending"`, "needs a config_path or port_file"},
		{`"https": true`, `"https": null`, "proxy.https: null must be true or false"},
		{`"password": true, `, ``, "proxy.password: missing"},
		{`"/web/"`, `"/"`, "redirect / to itself"},
		{`"/web/"`, `"web"`, "path starting with /"},
		{`"/web/"`, `"/a b"`, "spaces or quotes"},
		{`"args"`, `"extra": 1, "args"`, `"extra": not a key`},
		{`"https"`, `"trusted_only": true, "https"`, `proxy."trusted_only": not a key`},
	} {
		bad := strings.Replace(good, c.old, c.new, 1)
		if bad == good {
			t.Fatalf("%s isn't in the good answer", c.old)
		}
		code, out := checked("check", service(t, answers(bad)))
		if code != 1 || strings.Count(out, "FAIL") != 1 || !strings.Contains(out, c.want) {
			t.Errorf("%s → %s: exit %d, want only %q\n%s", c.old, c.new, code, c.want, out)
		}
	}
}

func TestBadBehaviour(t *testing.T) {
	t.Setenv("APP_PORT", "10001")
	for name, c := range map[string]struct{ body, want string }{
		"exit status":     {answers(good) + "echo broken config >&2\nexit 3\n", "exit status 3; stderr says:\n        broken config"},
		"silent failure":  {"exit 3\n", "without an explanation on stderr"},
		"no output":       {"", "nothing on stdout"},
		"other output":    {"echo hello\n" + answers(good), "isn't exactly one JSON object"},
		"two objects":     {answers(good + good), "isn't exactly one JSON object"},
		"null":            {answers("null"), "isn't exactly one JSON object"},
		"creates files":   {`mkdir -p "$HOME/.local/state/app"` + "\n" + answers(good), "~/.local/state/app"},
		"background":      {"sleep 5 &\n" + answers(good), "left a process running"},
		"environment":     {`cat <<J` + "\n" + strings.Replace(good, `"port": 1`, `"port": ${APP_PORT:-1}`, 1) + "\nJ\n", "port: 10001, but 1 from /"},
		"empty home only": {`[ -d "$HOME/there" ] || { echo no home >&2; exit 1; }` + "\n" + answers(good), "in an empty home, as before its first start: exit status 1"},
	} {
		t.Run(name, func(t *testing.T) {
			home := t.TempDir()
			os.Mkdir(filepath.Join(home, "there"), 0o755)
			t.Setenv("HOME", home)
			if code, out := checked("check", service(t, c.body)); code != 1 || !strings.Contains(out, c.want) {
				t.Errorf("exit %d, want %q\n%s", code, c.want, out)
			}
		})
	}
}

// A program that serves instead of answering is stopped, children included, and isn't run in the real home.
func TestTimeout(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	code, out := checked("check", service(t, "touch \"$HOME/ran\"\nsleep 30\n"))
	if code != 1 || !strings.Contains(out, "no answer within 3s") {
		t.Errorf("exit %d\n%s", code, out)
	}
	if _, err := os.Stat(filepath.Join(home, "ran")); err == nil {
		t.Error("it was run in the real home too")
	}
}

// A program that doesn't mention whodis is never run.
func TestUnrelatedIsNotRun(t *testing.T) {
	dir := t.TempDir()
	bin, ran := filepath.Join(dir, "app"), filepath.Join(dir, "ran")
	os.WriteFile(bin, []byte("#!/bin/sh\ntouch "+ran+"\n"), 0o755)
	if code, out := checked("check", bin); code != 1 || !strings.Contains(out, "wasn't run") {
		t.Errorf("exit %d\n%s", code, out)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("it was run")
	}
}

func TestHealth(t *testing.T) {
	for _, c := range []struct {
		status, exit int
		want         string
	}{{200, 0, "answers 200"}, {302, 1, "answers 302"}, {401, 1, "answers 401"}, {0, 0, "nothing listens"}} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/health" {
				t.Errorf("asked for %s", r.URL.Path)
			}
			w.Header().Set("Location", "/login")
			w.WriteHeader(c.status)
		}))
		_, port, _ := strings.Cut(s.Listener.Addr().String(), ":")
		if c.status == 0 {
			s.Close()
		}
		code, out := checked("check", service(t, answers(strings.Replace(good, `"port": 1`, `"port": `+port, 1))))
		s.Close()
		if code != c.exit || !strings.Contains(out, c.want) {
			t.Errorf("%d: exit %d, want %d and %q\n%s", c.status, code, c.exit, c.want, out)
		}
	}
}

func TestFind(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	bin := filepath.Join(home, ".local", "bin")
	os.MkdirAll(bin, 0o755)
	os.WriteFile(filepath.Join(bin, "whodis-test-app"), nil, 0o755)
	os.WriteFile(filepath.Join(bin, "not-executable"), nil, 0o644)
	if p, err := find("whodis-test-app"); err != nil || p != filepath.Join(bin, "whodis-test-app") {
		t.Errorf("find = %s, %v", p, err)
	}
	for _, s := range []string{"whodis-test-missing", "not-executable", "/nowhere/app", home} {
		if p, err := find(s); err == nil {
			t.Errorf("find(%s) = %s", s, p)
		}
	}
}

// Anything but check is refused. That includes `whodis whodis`: consumers may ask this program too, since it
// contains the word, and it isn't a service.
func TestUsage(t *testing.T) {
	for _, args := range [][]string{nil, {"whodis"}, {"check"}, {"check", "a", "b"}, {"check", "--x"}, {"check", "/nowhere/app"}} {
		if code, out := checked(args...); code != 2 {
			t.Errorf("%v: exit %d\n%s", args, code, out)
		}
	}
	if code, out := checked("help"); code != 0 || !strings.Contains(out, "whodis check <service>") {
		t.Errorf("help: exit %d\n%s", code, out)
	}
}

// The version checked is the one CONTRACT.md is at.
func TestContractVersion(t *testing.T) {
	b, err := os.ReadFile("../../CONTRACT.md")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), fmt.Sprintf("**Version %s**", contract)) || !strings.HasPrefix(contract, fmt.Sprint(major, ".")) {
		t.Errorf("this checks version %s, major %d; CONTRACT.md is at another", contract, major)
	}
}
