package watchapps

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// googleMarks are names that only appear in a module when it uses a Google
// service or library. The platform does without them (docs/WATCH_APPS.md), and
// the watch, the phone app and the developer tool all refuse such an app. An
// app may still say the word "Google" in its text.
var googleMarks = []string{
	"googleapis.com", "google.com", "gstatic.com", "googleusercontent.com", "googletagmanager",
	"google-analytics", "googlesyndication", "doubleclick.net", "ggpht.com", "goo.gl", "withgoogle.com",
	"firebaseio.com", "firebaseapp.com", "firebase-", "crashlytics", "com.google.", "com/google/",
	"youtube.com", "youtu.be",
}

// GoogleMark returns the first Google name in b, or "".
func GoogleMark(b []byte) string {
	low := bytes.ToLower(b)
	for _, m := range googleMarks {
		if bytes.Contains(low, []byte(m)) {
			return m
		}
	}
	return ""
}

// googleDeps finds Google libraries in the files that declare dependencies.
var googleDeps = regexp.MustCompile(`(?i)(github\.com/(google|googleapis|firebase|googlemaps)/|google\.golang\.org/|cloud\.google\.com/|` +
	`firebase|com\.google\.|@google(-cloud|maps)?/|play-services|googleapis|google-cloud|google_maps|googlemaps|gstatic\.com|fonts\.google)`)

var dependencyFiles = []string{
	"cargo.toml", "cargo.lock", "go.mod", "go.sum", "package.json", "package-lock.json", "yarn.lock", "pnpm-lock.yaml",
	"build.zig.zon", "asconfig.json", "cmakelists.txt", "makefile", "requirements.txt", "pyproject.toml", ".gitmodules",
}

// CheckSource looks for Google dependencies in a source tree: in the
// dependency lists, and in what the code includes or links to.
func CheckSource(dir string) error {
	var found []error
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := strings.ToLower(d.Name())
		if d.IsDir() {
			if path != dir && (name == ".git" || name == "target" || name == "build" || name == "zig-cache") {
				return filepath.SkipDir
			}
			return nil
		}
		deps := slices.Contains(dependencyFiles, name)
		code := slices.Contains([]string{".c", ".h", ".cc", ".cpp", ".hpp", ".rs", ".go", ".zig", ".ts", ".js", ".wat", ".sh"}, filepath.Ext(name))
		if !d.Type().IsRegular() || (!deps && !code) {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if m := googleDeps.Find(raw); deps && m != nil {
			found = append(found, fmt.Errorf("%s: Google dependency %q", path, m))
		} else if m := GoogleMark(raw); m != "" {
			found = append(found, fmt.Errorf("%s: Google service %q", path, m))
		}
		return nil
	})
	return errors.Join(append(found, err)...)
}
