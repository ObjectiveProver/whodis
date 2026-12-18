package configfile

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestUpdateFromTemplate(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(cfg, []byte(`{"editor":"vim","services":[{"unit":"a.service"}],"custom":1,"nested":{"x":1}}`), 0o600)
	tmpl := []byte(`{"version":2,"editor":"","bin_dir":"~/.local/bin","services":[],"nested":{"x":2,"y":3}}`)

	res, err := UpdateFromTemplate(cfg, tmpl)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"bin_dir", "nested.y", "version"}; !reflect.DeepEqual(res.Added, want) {
		t.Errorf("added %v, want %v", res.Added, want)
	}
	if res.OldVersion != 0 || res.NewVersion != 2 {
		t.Errorf("version %d → %d, want 0 → 2", res.OldVersion, res.NewVersion)
	}
	var got map[string]any
	b, _ := os.ReadFile(cfg)
	json.Unmarshal(b, &got)
	want := map[string]any{
		"version":  float64(2),
		"editor":   "vim",                                      // existing value kept
		"services": []any{map[string]any{"unit": "a.service"}}, // array kept
		"custom":   float64(1),                                 // field not in the template kept
		"nested":   map[string]any{"x": float64(1), "y": float64(3)},
		"bin_dir":  "~/.local/bin",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("merged config %v, want %v", got, want)
	}
	if fi, _ := os.Stat(cfg); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, want the original 0600", fi.Mode().Perm())
	}

	// Nothing missing: the file isn't rewritten.
	before, _ := os.Stat(cfg)
	if res, err := UpdateFromTemplate(cfg, tmpl); err != nil || len(res.Added) != 0 || res.NewVersion != 2 {
		t.Fatalf("second update: %+v %v", res, err)
	}
	if after, _ := os.Stat(cfg); !after.ModTime().Equal(before.ModTime()) {
		t.Error("file rewritten although nothing changed")
	}

	// An older version is raised even when no field is missing (a setting was removed); existing fields
	// still stay.
	os.WriteFile(cfg, []byte(`{"version":1,"editor":"vim","old_setting":true}`), 0o644)
	res, _ = UpdateFromTemplate(cfg, []byte(`{"version":2,"editor":""}`))
	if len(res.Added) != 0 || res.OldVersion != 1 || res.NewVersion != 2 {
		t.Errorf("version-only update: %+v", res)
	}
	if v, _ := FileVersion(cfg); v != 2 {
		t.Errorf("FileVersion = %d, want 2", v)
	}
	// A newer config is never downgraded.
	os.WriteFile(cfg, []byte(`{"version":5}`), 0o644)
	if res, _ := UpdateFromTemplate(cfg, []byte(`{"version":2}`)); res.NewVersion != 5 {
		t.Errorf("downgraded to %d", res.NewVersion)
	}
}

func TestCommand(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	cfg := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(cfg, []byte(`{"version": 1, "a": 1}`), 0o644)
	tmpl := []byte(`{"version": 2, "a": 0, "b": "x"}`)
	run := func(args ...string) (string, error) {
		var b strings.Builder
		err := Command(&b, "app", args, cfg, tmpl, 2)
		return b.String(), err
	}
	if out, err := run("version"); err != nil || !strings.Contains(out, "version 1, current is 2 (app config update") {
		t.Errorf("version: %q %v", out, err)
	}
	if out, err := run("update"); err != nil || !strings.Contains(out, "version 1 → 2, added b") {
		t.Errorf("update: %q %v", out, err)
	}
	if out, err := run("update"); err != nil || !strings.Contains(out, "up to date (version 2)") {
		t.Errorf("update again: %q %v", out, err)
	}
	if out, _ := run("template"); out != string(tmpl) {
		t.Errorf("template: %q", out)
	}
	other := filepath.Join(t.TempDir(), "other.json")
	if out, _ := run("path", other); out != other+"\n" {
		t.Errorf("path: %q", out)
	}
	if _, err := run(); err == nil || !strings.Contains(err.Error(), "usage: app config") {
		t.Errorf("no args: %v", err)
	}
	if _, err := run("frobnicate"); err == nil {
		t.Error("unknown subcommand accepted")
	}
}
