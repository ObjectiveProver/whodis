// Command whodis checks that a service follows the whodis contract (CONTRACT.md).
//
//	whodis check <service>
//
// It is written from the contract alone and shares no code with any service or tool, so it can't repeat their
// mistakes.
package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const usage = `usage: whodis check <service>

Checks that a service follows the whodis contract, version ` + contract + `.

<service> is the path of its executable, or a name to look for on PATH and in
~/.local/bin. The service is asked with "<service> whodis" and never started;
its health check is tried only if it is already running.

Exit status: 0 it follows the contract, 1 it doesn't, 2 it couldn't be checked.
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 1 && (args[0] == "help" || args[0] == "-h" || args[0] == "--help") {
		fmt.Fprint(stdout, usage)
		return 0
	}
	if len(args) != 2 || args[0] != "check" || strings.HasPrefix(args[1], "-") {
		fmt.Fprint(stderr, usage)
		return 2
	}
	bin, err := find(args[1])
	if err != nil {
		fmt.Fprintln(stderr, "whodis:", err)
		return 2
	}
	fmt.Fprintf(stdout, "%s, against contract %s\n\n", bin, contract)
	r := &report{w: stdout}
	if err := check(r, bin); err != nil {
		fmt.Fprintln(stderr, "whodis:", err)
		return 2
	}
	fmt.Fprintf(stdout, "\n%s\n", r.summary(filepath.Base(bin)))
	if r.count[fail] > 0 {
		return 1
	}
	return 0
}

// find is the absolute path of the executable that service names.
func find(service string) (string, error) {
	path := service
	if !strings.Contains(service, "/") {
		p, err := exec.LookPath(service)
		if err != nil {
			home, _ := os.UserHomeDir()
			p = filepath.Join(home, ".local", "bin", service)
			if _, err := os.Stat(p); err != nil {
				return "", fmt.Errorf("no %s on PATH or in ~/.local/bin (give a path for one elsewhere, e.g. ./%s)", service, service)
			}
		}
		path = p
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	fi, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() || fi.Mode().Perm()&0o111 == 0 {
		return "", errors.New(path + " is not an executable file")
	}
	return path, nil
}

////////////////////////////////////////////////////////////////////////////////
// Report
////////////////////////////////////////////////////////////////////////////////

type level int

const (
	pass level = iota
	fail       // breaks a "must"
	warn       // goes against a "should"
	skip       // couldn't be checked now
	wait       // the service says the value isn't defined yet
)

// report prints results as they come and counts them.
type report struct {
	w      io.Writer
	count  [5]int
	failed []string
}

func (r *report) add(l level, format string, a ...any) {
	r.count[l]++
	text := fmt.Sprintf(format, a...)
	if l == fail {
		r.failed = append(r.failed, text)
	}
	text = strings.ReplaceAll(text, "\n", "\n        ")
	fmt.Fprintf(r.w, "  %-4s  %s\n", [...]string{"ok", "FAIL", "warn", "skip", "wait"}[l], text)
}

func (r *report) summary(name string) string {
	s := name + " follows the contract"
	if n := r.count[fail]; n > 0 {
		s = fmt.Sprintf("%s doesn't follow the contract: %d failed", name, n)
	}
	if n := r.count[warn]; n > 0 {
		s += fmt.Sprintf(", %d to improve", n)
	}
	if n := r.count[wait]; n > 0 {
		s += fmt.Sprintf(", %d not defined yet", n)
	}
	if n := r.count[skip]; n > 0 {
		s += fmt.Sprintf(", %d not checked", n)
	}
	return s
}
