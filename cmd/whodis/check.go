package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

const (
	contract = "1.0" // the version of CONTRACT.md this checks
	major    = 1     // what the "whodis" key must say
	command  = "whodis"

	timeout = 3 * time.Second        // a service must answer within this
	slow    = 500 * time.Millisecond // and should take far less
)

// check asks bin about itself and reports how the answer compares with the contract. An error means the
// check itself couldn't be done.
func check(r *report, bin string) error {
	b, err := os.ReadFile(bin)
	if err != nil {
		return err
	}
	if !bytes.Contains(b, []byte(command)) {
		// Consumers never run such a program, and neither does this.
		r.add(fail, "the executable doesn't contain the text %q, so it wasn't run", command)
		return nil
	}
	r.add(pass, "the executable contains the text %q", command)

	// The empty home comes first: a program that starts serving instead of answering does less harm there.
	fresh, err := checkEmptyHome(r, bin)
	if err != nil {
		return err
	}
	if fresh.timedOut {
		r.add(skip, "in the user's home: not asked, since it would run too long there too")
		return nil
	}

	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	a := ask(bin, cwd, os.Environ())
	if a.problem != "" {
		r.add(fail, "in the user's home: %s", a.problem)
		return nil
	}
	r.add(pass, "in the user's home: answers with one JSON object")
	if a.took > slow {
		r.add(warn, "took %d ms to answer; it should take far less than %s", a.took.Milliseconds(), timeout)
	}
	checkSameElsewhere(r, bin, a)
	if !checkVersion(r, a.keys) {
		return nil
	}
	checkKeys(r, a.keys, filepath.Base(bin))
	// Before the first start is when values are "pending", so that answer's keys count too.
	if fresh.keys != nil {
		f := &report{w: io.Discard}
		if checkVersion(f, fresh.keys) {
			checkKeys(f, fresh.keys, filepath.Base(bin))
		}
		for _, p := range f.failed {
			if !slices.Contains(r.failed, p) {
				r.add(fail, "in an empty home: %s", p)
			}
		}
	}
	checkHealth(r, a.keys)
	return nil
}

////////////////////////////////////////////////////////////////////////////////
// Asking
////////////////////////////////////////////////////////////////////////////////

type answer struct {
	keys     map[string]json.RawMessage
	took     time.Duration
	problem  string // why there is no usable answer
	timedOut bool
}

// ask runs `bin whodis` in dir with env and reads its answer.
func ask(bin, dir string, env []string) answer {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, bin, command)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = dir, env, &stdout, &stderr
	// Its own process group, so whatever it started is stopped with it.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 500 * time.Millisecond
	start := time.Now()
	err := cmd.Run()
	a := answer{took: time.Since(start)}
	if cmd.Process != nil {
		syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) // anything left in the background
	}

	var exit *exec.ExitError
	switch {
	case ctx.Err() != nil:
		a.timedOut = true
		a.problem = fmt.Sprintf("no answer within %s", timeout)
	case errors.Is(err, exec.ErrWaitDelay):
		a.problem = "it left a process running in the background"
	case errors.As(err, &exit):
		a.problem = exit.String()
		if stderr.Len() == 0 {
			a.problem += ", without an explanation on stderr"
		}
	case err != nil:
		a.problem = err.Error()
	default:
		a.keys, a.problem = parse(stdout.Bytes())
		return a
	}
	if s := strings.TrimSpace(stderr.String()); s != "" {
		a.problem += "; stderr says:\n" + clip(s)
	}
	return a
}

// parse reads out as exactly one JSON object.
func parse(out []byte) (keys map[string]json.RawMessage, problem string) {
	switch text := bytes.TrimSpace(out); {
	case len(text) == 0:
		return nil, "nothing on stdout"
	case !utf8.Valid(text):
		return nil, "stdout isn't UTF-8"
	case json.Unmarshal(text, &keys) != nil || keys == nil:
		return nil, "stdout isn't exactly one JSON object:\n" + clip(string(text))
	}
	return keys, ""
}

// clip shortens s for display.
func clip(s string) string {
	const limit = 400
	if r := []rune(s); len(r) > limit {
		return string(r[:limit]) + "…"
	}
	return s
}

// environ is this process's environment reduced to the variables named, plus those in extra.
func environ(names []string, extra ...string) []string {
	var env []string
	for _, n := range names {
		if v, ok := os.LookupEnv(n); ok {
			env = append(env, n+"="+v)
		}
	}
	return append(env, extra...)
}

var (
	basicEnv = []string{"PATH", "USER", "LOGNAME", "LANG"}
	// homeEnv is what an answer may depend on: where the user's files are.
	homeEnv = append([]string{"HOME", "XDG_CONFIG_HOME", "XDG_STATE_HOME", "XDG_DATA_HOME", "XDG_CACHE_HOME", "XDG_RUNTIME_DIR"}, basicEnv...)
)

////////////////////////////////////////////////////////////////////////////////
// Behaviour
////////////////////////////////////////////////////////////////////////////////

// checkEmptyHome asks as if the service had never been started: it must answer, and create nothing.
func checkEmptyHome(r *report, bin string) (answer, error) {
	home, err := os.MkdirTemp("", "whodis-check-")
	if err != nil {
		return answer{}, err
	}
	defer os.RemoveAll(home)
	a := ask(bin, home, environ(basicEnv, "HOME="+home))
	if a.problem != "" {
		r.add(fail, "in an empty home, as before its first start: %s", a.problem)
	} else {
		r.add(pass, "in an empty home, as before its first start: answers with one JSON object")
	}
	var created []string
	err = filepath.WalkDir(home, func(p string, _ fs.DirEntry, err error) error {
		if err == nil && p != home {
			created = append(created, "~"+strings.TrimPrefix(p, home))
		}
		return err
	})
	if err != nil {
		return a, err
	}
	if len(created) > 0 {
		r.add(fail, "answering created files in the empty home; it must only read:\n%s", clip(strings.Join(created, "\n")))
	} else {
		r.add(pass, "answering creates nothing in the empty home")
	}
	return a, nil
}

// checkSameElsewhere asks again from / with only the variables an answer may depend on, and compares.
func checkSameElsewhere(r *report, bin string, first answer) {
	a := ask(bin, "/", environ(homeEnv))
	if a.problem != "" {
		r.add(fail, "from / with a minimal environment: %s", a.problem)
		return
	}
	var differ []string
	for _, k := range union(first.keys, a.keys) {
		if !sameJSON(first.keys[k], a.keys[k]) {
			differ = append(differ, fmt.Sprintf("%s: %s, but %s from /", k, show(first.keys[k]), show(a.keys[k])))
		}
	}
	if len(differ) > 0 {
		r.add(fail, "the answer depends on the environment or the working directory:\n%s", strings.Join(differ, "\n"))
		return
	}
	r.add(pass, "gives the same answer from / with a minimal environment")
}

func union(a, b map[string]json.RawMessage) []string {
	var keys []string
	for k := range a {
		keys = append(keys, k)
	}
	for k := range b {
		if _, ok := a[k]; !ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys
}

func sameJSON(a, b json.RawMessage) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	var x, y any
	return json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil && reflect.DeepEqual(x, y)
}

// checkHealth tries the health check, if the service is running.
func checkHealth(r *report, keys map[string]json.RawMessage) {
	port, isPort := integer(keys["port"])
	path, isPath := str(keys["health_path"])
	switch {
	case isPending(keys["port"]):
		r.add(skip, "health check: the port isn't defined yet; start the service to check it")
		return
	case !isPort || portProblem(keys["port"]) != "" || !isPath || healthPathProblem(keys["health_path"]) != "":
		r.add(skip, "health check: it needs a valid port and health_path")
		return
	}
	url := fmt.Sprintf("http://127.0.0.1:%d%s", port, path)
	client := &http.Client{
		Timeout:       timeout,
		Transport:     &http.Transport{DisableKeepAlives: true}, // no Proxy: always straight to 127.0.0.1
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Get(url)
	if errors.Is(err, syscall.ECONNREFUSED) {
		r.add(skip, "health check: nothing listens on 127.0.0.1:%d; start the service to check it", port)
		return
	}
	if err != nil {
		r.add(fail, "health check: %v", err)
		return
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		r.add(fail, "health check: GET %s answers %s, not 200", url, resp.Status)
		return
	}
	r.add(pass, "health check: GET %s answers 200", url)
}

////////////////////////////////////////////////////////////////////////////////
// Keys
////////////////////////////////////////////////////////////////////////////////

// checkVersion tells whether the answer is of the major version known here; the other keys mean nothing
// otherwise.
func checkVersion(r *report, keys map[string]json.RawMessage) bool {
	raw, ok := keys["whodis"]
	if !ok {
		r.add(fail, "whodis: missing; it must be %d", major)
		return false
	}
	if n, ok := integer(raw); !ok || n != major {
		r.add(fail, "whodis: %s; it must be %d, the major version checked here. The other keys weren't checked", show(raw), major)
		return false
	}
	r.add(pass, "whodis: %d", major)
	return true
}

// A rule returns what is wrong with a key's value, "" when nothing is.
type rule struct {
	key     string
	problem func(json.RawMessage) string
	pending bool // the key may also be "pending"
}

func checkKeys(r *report, keys map[string]json.RawMessage, file string) {
	apply(r, "", keys, []rule{
		{"name", func(raw json.RawMessage) string { return nameProblem(raw, file) }, false},
		{"description", descriptionProblem, false},
		{"args", argsProblem, false},
		{"port", portProblem, true},
		{"health_path", healthPathProblem, false},
		{"config_path", func(raw json.RawMessage) string { return pathProblem(raw, `""`) }, false},
		{"port_file", func(raw json.RawMessage) string { return pathProblem(raw, `""`) }, false},
		{"data_dir", func(raw json.RawMessage) string { return pathProblem(raw, "null") }, true},
		{"env_file", func(raw json.RawMessage) string { return pathProblem(raw, "null") }, true},
	}, "whodis", "proxy")

	if isPending(keys["port"]) || isPending(keys["data_dir"]) || isPending(keys["env_file"]) {
		if string(keys["config_path"]) == `""` && string(keys["port_file"]) == `""` {
			r.add(fail, `"pending" needs a config_path or port_file: that file's change tells consumers to ask again`)
		}
	}
	if p, ok := str(keys["health_path"]); ok && p != "/health" && healthPathProblem(keys["health_path"]) == "" {
		r.add(warn, "health_path: /health is recommended")
	}

	raw, ok := keys["proxy"]
	if !ok {
		r.add(fail, "proxy: missing")
		return
	}
	var proxy map[string]json.RawMessage
	if json.Unmarshal(raw, &proxy) != nil || proxy == nil {
		r.add(fail, "proxy: %s must be an object", show(raw))
		return
	}
	apply(r, "proxy.", proxy, []rule{
		{"https", boolProblem, false},
		{"password", boolProblem, false},
		{"redirect_root", redirectProblem, false},
	})
}

// apply checks the keys of one object: each rule's key must be there and follow it, and no key may be there
// that is neither a rule's nor in others.
func apply(r *report, prefix string, keys map[string]json.RawMessage, rules []rule, others ...string) {
	known := map[string]bool{}
	for _, k := range others {
		known[k] = true
	}
	for _, ru := range rules {
		known[ru.key] = true
		raw, ok := keys[ru.key]
		if !ok {
			r.add(fail, "%s%s: missing", prefix, ru.key)
		} else if ru.pending && isPending(raw) {
			r.add(wait, "%s%s: not defined yet", prefix, ru.key)
		} else if p := ru.problem(raw); p != "" {
			r.add(fail, "%s%s: %s %s", prefix, ru.key, show(raw), p)
		} else {
			r.add(pass, "%s%s: %s", prefix, ru.key, show(raw))
		}
	}
	for _, k := range union(keys, nil) {
		if !known[k] {
			r.add(fail, "%s%q: not a key of contract %s; a service must not add its own", prefix, k, contract)
		}
	}
}

var (
	dnsLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	variable = regexp.MustCompile(`\$|%[A-Za-z]`) // $HOME, ${HOME}, systemd's %h
)

func nameProblem(raw json.RawMessage, file string) string {
	s, ok := str(raw)
	switch {
	case !ok:
		return "must be a string"
	case !dnsLabel.MatchString(s):
		return "must be lowercase letters, digits and inner dashes, 63 characters at most"
	case s != file:
		return fmt.Sprintf("must be the executable's file name, %q", file)
	}
	return ""
}

func descriptionProblem(raw json.RawMessage) string {
	s, ok := str(raw)
	switch {
	case !ok:
		return "must be a string"
	case strings.TrimSpace(s) == "":
		return "must describe the service"
	case strings.ContainsAny(s, "\r\n"):
		return "must be one line"
	}
	return ""
}

func argsProblem(raw json.RawMessage) string {
	var args []json.RawMessage
	if json.Unmarshal(raw, &args) != nil || args == nil {
		return "must be an array of strings ([] for none)"
	}
	for _, a := range args {
		if _, ok := str(a); !ok {
			return "must hold only strings"
		}
	}
	return ""
}

func portProblem(raw json.RawMessage) string {
	if n, ok := integer(raw); !ok || n < 1 || n > 65535 {
		return "must be an integer from 1 to 65535, or \"pending\" until there is one"
	}
	return ""
}

func healthPathProblem(raw json.RawMessage) string {
	if s, ok := str(raw); !ok || !strings.HasPrefix(s, "/") {
		return "must be a string starting with /"
	}
	return ""
}

// pathProblem checks a path that is none (`""` or `null`) when it doesn't apply.
func pathProblem(raw json.RawMessage, none string) string {
	if string(raw) == none {
		return ""
	}
	s, ok := str(raw)
	switch {
	case !ok || !strings.HasPrefix(s, "/") && !strings.HasPrefix(s, "~/"):
		return "must be an absolute path or start with ~/ (" + none + " for none)"
	case variable.MatchString(s):
		return "must not contain variables such as $HOME or %h"
	}
	return ""
}

func boolProblem(raw json.RawMessage) string {
	if s := string(raw); s != "true" && s != "false" {
		return "must be true or false"
	}
	return ""
}

func redirectProblem(raw json.RawMessage) string {
	s, ok := str(raw)
	switch {
	case !ok:
		return `must be a string ("" for none)`
	case s == "":
		return ""
	case s == "/":
		return "would redirect / to itself"
	case !strings.HasPrefix(s, "/") && !strings.Contains(s, "://"):
		return "must be a path starting with / or a full URL"
	case strings.ContainsAny(s, " \t\r\n\"'"):
		return "must not contain spaces or quotes"
	}
	return ""
}

////////////////////////////////////////////////////////////////////////////////
// JSON values
////////////////////////////////////////////////////////////////////////////////

// str is raw as a string; ok is false for any other type, null included.
func str(raw json.RawMessage) (s string, ok bool) {
	if len(raw) == 0 || raw[0] != '"' {
		return "", false
	}
	return s, json.Unmarshal(raw, &s) == nil
}

// integer is raw as an integer, written as one: 10000.0 isn't, and many JSON readers refuse it.
func integer(raw json.RawMessage) (int, bool) {
	n, err := strconv.Atoi(string(raw))
	return n, err == nil
}

// isPending tells whether raw is "pending": a value that exists but isn't defined yet.
func isPending(raw json.RawMessage) bool {
	s, _ := str(raw)
	return s == "pending"
}

// show is raw on one line, for display.
func show(raw json.RawMessage) string {
	if raw == nil {
		return "(missing)"
	}
	var b bytes.Buffer
	if json.Compact(&b, raw) != nil {
		return string(raw)
	}
	return clip(b.String())
}
