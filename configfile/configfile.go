// Package configfile keeps a server's or tool's config.json in step with the template its new version
// ships: `<binary> config update` ([Command]) adds the template's new fields to an existing config without
// changing or removing anything already there.
package configfile

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/ObjectiveProver/whodis"
)

////////////////////////////////////////////////////////////////////////////////
// Updating a config from its template
////////////////////////////////////////////////////////////////////////////////

// UpdateResult says what UpdateFromTemplate changed.
type UpdateResult struct {
	Added                  []string // added fields, as dotted paths
	OldVersion, NewVersion int      // equal when the version didn't change
}

// UpdateFromTemplate adds the template's fields that are missing from the config file at path, recursing
// into objects. Existing fields and values are never changed or removed, including ones the template
// doesn't have. The one exception is "version", which is raised to the template's. When nothing changes,
// the file is left untouched.
func UpdateFromTemplate(path string, template []byte) (UpdateResult, error) {
	var cur, tmpl map[string]any
	if err := readJSON(path, &cur); err != nil {
		return UpdateResult{}, err
	}
	if err := json.Unmarshal(template, &tmpl); err != nil {
		return UpdateResult{}, fmt.Errorf("parse template: %w", err)
	}
	res := UpdateResult{OldVersion: versionOf(cur)}
	res.Added = mergeMissing(cur, tmpl, "")
	if tv := versionOf(tmpl); tv > versionOf(cur) {
		cur["version"] = tv
	}
	res.NewVersion = versionOf(cur)
	if len(res.Added) == 0 && res.NewVersion == res.OldVersion {
		return res, nil
	}
	return res, writeJSON(path, cur)
}

// FileVersion reads the "version" field of the config file at path (0 when it has none).
func FileVersion(path string) (int, error) {
	var cur map[string]any
	if err := readJSON(path, &cur); err != nil {
		return 0, err
	}
	return versionOf(cur), nil
}

// mergeMissing copies keys from src that dst lacks; where both have an object it recurses. Arrays and
// other values already in dst are kept as is. It returns the added keys as dotted paths, sorted.
func mergeMissing(dst, src map[string]any, prefix string) []string {
	keys := make([]string, 0, len(src))
	for k := range src {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var added []string
	for _, k := range keys {
		cur, ok := dst[k]
		if !ok {
			dst[k] = src[k]
			added = append(added, prefix+k)
			continue
		}
		a, aok := cur.(map[string]any)
		b, bok := src[k].(map[string]any)
		if aok && bok {
			added = append(added, mergeMissing(a, b, prefix+k+".")...)
		}
	}
	return added
}

// versionOf is the "version" field of a decoded config (0 when it has none).
func versionOf(m map[string]any) int {
	switch v := m["version"].(type) {
	case float64:
		return int(v)
	case int:
		return v
	}
	return 0
}

// readJSON decodes the JSON object in the file at path; an empty object for "null".
func readJSON(path string, v *map[string]any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	if *v == nil {
		*v = map[string]any{}
	}
	return nil
}

// writeJSON replaces the file at path with v, indented, keeping the file's permissions. It writes beside
// the file and renames, so a reader never sees half of it.
func writeJSON(path string, v map[string]any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), fi.Mode().Perm()); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

////////////////////////////////////////////////////////////////////////////////
// Command: `<app> config version|update|path|template`
////////////////////////////////////////////////////////////////////////////////

// Command runs `<app> config version|update|path|template [CONFIG]`:
//
//   - version compares the config's "version" with current, the version this build expects;
//   - update adds the template's new fields ([UpdateFromTemplate]);
//   - path prints the config file used;
//   - template prints the default config the binary embeds.
//
// path is the config file used when CONFIG isn't given. An installer can run `<app> config update <file>`
// to bring an existing config up to date.
func Command(w io.Writer, app string, args []string, path string, template []byte, current int) error {
	use := fmt.Errorf("usage: %s config version|update|path|template [CONFIG]", app)
	if len(args) == 0 || len(args) > 2 {
		return use
	}
	if len(args) == 2 {
		path = whodis.ExpandTilde(args[1])
	}
	shown := whodis.Tilde(path)
	switch args[0] {
	case "version":
		v, err := FileVersion(path)
		if err != nil {
			return err
		}
		switch {
		case v < current:
			fmt.Fprintf(w, "%s: version %d, current is %d (%s config update adds the new settings)\n", shown, v, current, app)
		case v > current:
			fmt.Fprintf(w, "%s: version %d, newer than this %s's %d\n", shown, v, app, current)
		default:
			fmt.Fprintf(w, "%s: version %d (current)\n", shown, v)
		}
	case "update":
		res, err := UpdateFromTemplate(path, template)
		if err != nil {
			return err
		}
		if len(res.Added) == 0 && res.OldVersion == res.NewVersion {
			fmt.Fprintf(w, "%s is up to date (version %d)\n", shown, res.NewVersion)
			return nil
		}
		msg := fmt.Sprintf("updated %s: version %d → %d", shown, res.OldVersion, res.NewVersion)
		if len(res.Added) > 0 {
			msg += ", added " + strings.Join(res.Added, ", ")
		}
		fmt.Fprintln(w, msg)
	case "path":
		fmt.Fprintln(w, path)
	case "template":
		_, err := w.Write(template)
		return err
	default:
		return use
	}
	return nil
}
