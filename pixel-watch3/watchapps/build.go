package watchapps

// Reproducible builds. The author signs the hash of a module; nothing in that
// signature says the module was made from the source it points to. So the
// author's release names a commit and a directory, the catalogue keeps a copy
// of that directory (source.tar), and it builds the module again from it with
// the same compiler: if the bytes differ, the app is refused. Then "open
// source" is something a program has checked, not a promise.
//
// The recipe is fixed and the source cannot change it: every .c file directly
// in the app's directory, in name order, with the flags below, linked by
// wasm-ld and packed with manifest.json. No script of the author ever runs.

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"fiatjaf.com/nostr"
)

const (
	// BuildToolchain is the compiler the catalogue builds every app with, and
	// BuildLLVM the version its clang and wasm-ld report. Changing it changes
	// the bytes of every app: only together with the catalogue's workflows.
	BuildToolchain = "wasi-sdk-35"
	BuildLLVM      = "23.1.6"

	// MaxSourceBytes bounds the source of one app, as the catalogue keeps it.
	MaxSourceBytes = 8 << 20
	maxSourceFiles = 1000
)

// The same flags as sdk/build.sh.
var (
	compileFlags = []string{"--target=wasm32", "-Os", "-nostdlib", "-ffreestanding", "-Wall", "-Wextra", "-Werror", "-I."}
	linkFlags    = []string{"--no-entry", "--strip-all", "-z", "stack-size=16384"}
)

var (
	commitPattern = regexp.MustCompile(`^[0-9a-f]{40}([0-9a-f]{24})?$`)
	sourcePath    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]*(/[A-Za-z0-9_][A-Za-z0-9._-]*)*$`)
	// #embed puts a file's bytes into the module; the include check does not
	// follow it, so it is not allowed.
	embedDirective = regexp.MustCompile(`#\s*embed\b|__has_embed`)
)

// validSourcePath accepts "" (the whole repository) or a clean relative path.
func validSourcePath(p string) bool {
	return p == "" || (len(p) <= 200 && sourcePath.MatchString(p) && !slices.Contains(strings.Split(p, "/"), ".."))
}

// SourceOf reads the source an asset event names: the commit and the
// directory of the app in its repository ("" is the top).
func SourceOf(asset nostr.Event) (commit, dir string, err error) {
	commit, dir = first(asset.Tags, "commit"), first(asset.Tags, "source_path")
	switch {
	case commit == "":
		return "", "", errors.New("the release names no source commit")
	case !commitPattern.MatchString(commit) || len(all(asset.Tags, "commit")) != 1:
		return "", "", errors.New("the source commit must be one full git commit id, in lower case")
	case !validSourcePath(dir) || len(all(asset.Tags, "source_path")) > 1:
		return "", "", errors.New("the source path must be a plain relative directory")
	}
	return commit, dir, nil
}

// ---- the source -------------------------------------------------------------

// SourceTar reads the files below dir at commit out of a git repository and
// writes them as a tar that comes out the same for everyone: names in order,
// no time, no owner, only plain files. Links and submodules are refused, since
// their content is not in the commit.
func SourceTar(repo, commit, dir string) ([]byte, error) {
	if !validSourcePath(dir) {
		return nil, errors.New("the source path must be a plain relative directory")
	}
	git := func(args ...string) ([]byte, error) {
		cmd := exec.Command("git", append([]string{"-C", repo, "-c", "core.quotePath=off"}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("git %s: %w %s", args[0], err, strings.TrimSpace(stderr.String()))
		}
		return out, nil
	}
	args := []string{"ls-tree", "-r", "-l", "-z", "--full-tree", commit + "^{commit}"}
	prefix := ""
	if dir != "" {
		prefix = dir + "/"
		args = append(args, "--", prefix)
	}
	out, err := git(args...)
	if err != nil {
		return nil, err
	}
	type entry struct{ name, mode, blob string }
	var entries []entry
	total := 0
	for _, line := range strings.Split(strings.TrimRight(string(out), "\x00"), "\x00") {
		head, name, ok := strings.Cut(line, "\t")
		f := strings.Fields(head)
		if !ok || len(f) != 4 || !strings.HasPrefix(name, prefix) {
			continue
		}
		rel := strings.TrimPrefix(name, prefix)
		switch f[0] {
		case "100644", "100755":
		case "120000":
			return nil, fmt.Errorf("%s is a symbolic link: the source must hold the file itself", rel)
		case "160000":
			return nil, fmt.Errorf("%s is a submodule: the source must be in the repository itself", rel)
		default:
			return nil, fmt.Errorf("%s: unknown kind of file %s", rel, f[0])
		}
		var size int
		if _, err := fmt.Sscan(f[3], &size); err != nil {
			return nil, err
		}
		if total += size; total > MaxSourceBytes || len(entries) >= maxSourceFiles {
			return nil, fmt.Errorf("the source is larger than %d MB or %d files", MaxSourceBytes>>20, maxSourceFiles)
		}
		if !filepath.IsLocal(rel) || strings.Contains(rel, "\\") {
			return nil, fmt.Errorf("%q is not a name the source may have", rel)
		}
		entries = append(entries, entry{rel, f[0], f[2]})
	}
	if len(entries) == 0 {
		return nil, fmt.Errorf("the commit has no files in %q", dir)
	}
	slices.SortFunc(entries, func(a, b entry) int { return strings.Compare(a.name, b.name) })
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	for _, e := range entries {
		body, err := git("cat-file", "blob", e.blob)
		if err != nil {
			return nil, err
		}
		mode := int64(0o644)
		if e.mode == "100755" {
			mode = 0o755
		}
		if err := w.WriteHeader(&tar.Header{
			Typeflag: tar.TypeReg, Name: e.name, Mode: mode, Size: int64(len(body)),
			ModTime: time.Unix(0, 0), Format: tar.FormatPAX,
		}); err != nil {
			return nil, err
		}
		if _, err := w.Write(body); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// UnpackSource writes a source.tar into an empty directory. It takes only what
// SourceTar writes: plain files with local names, within the limits.
func UnpackSource(archive []byte, dir string) error {
	if len(archive) > MaxSourceBytes+maxSourceFiles*1536+10240 {
		return errors.New("source.tar is too large")
	}
	r := tar.NewReader(bytes.NewReader(archive))
	seen := map[string]bool{}
	for n := 0; ; n++ {
		h, err := r.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("source.tar: %w", err)
		}
		switch {
		case n >= maxSourceFiles:
			return errors.New("source.tar has too many files")
		case h.Typeflag != tar.TypeReg:
			return fmt.Errorf("source.tar: %q is not a plain file", h.Name)
		case !filepath.IsLocal(h.Name) || strings.Contains(h.Name, "\\") || path.Clean(h.Name) != h.Name || seen[h.Name]:
			return fmt.Errorf("source.tar: %q is not a name the source may have", h.Name)
		case h.Size < 0 || h.Size > MaxSourceBytes:
			return fmt.Errorf("source.tar: %q is too large", h.Name)
		}
		seen[h.Name] = true
		to := filepath.Join(dir, filepath.FromSlash(h.Name))
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		f, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return err
		}
		_, err = io.Copy(f, io.LimitReader(r, h.Size))
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
	}
}

// ---- the build --------------------------------------------------------------

// Toolchain names the compiler and the linker.
type Toolchain struct{ Clang, WasmLD string }

// DefaultToolchain takes CLANG and WASM_LD, or clang and wasm-ld on the PATH.
func DefaultToolchain() Toolchain {
	t := Toolchain{os.Getenv("CLANG"), os.Getenv("WASM_LD")}
	if t.Clang == "" {
		t.Clang = "clang"
	}
	if t.WasmLD == "" {
		t.WasmLD = "wasm-ld"
	}
	return t
}

// toolEnv is the environment of the compiler without the variables that would
// make it read other files or change its output.
func toolEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		switch {
		case slices.Contains([]string{"CPATH", "C_INCLUDE_PATH", "CPLUS_INCLUDE_PATH", "OBJC_INCLUDE_PATH", "COMPILER_PATH",
			"LIBRARY_PATH", "GCC_EXEC_PREFIX", "SOURCE_DATE_EPOCH", "CL", "_CL_", "ZERO_AR_DATE"}, strings.ToUpper(name)),
			strings.HasPrefix(strings.ToUpper(name), "CCC_"), strings.HasPrefix(name, "LC_"), name == "LANG":
			continue
		}
		env = append(env, kv)
	}
	return append(env, "LC_ALL=C")
}

func (t Toolchain) run(ctx context.Context, dir string, quiet bool, name string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir, cmd.Env = dir, toolEnv()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		if quiet || stderr.Len() == 0 {
			return nil, fmt.Errorf("%s failed: %w", filepath.Base(name), err)
		}
		return nil, fmt.Errorf("%s failed: %s", filepath.Base(name), strings.TrimSpace(ShownText(stderr.String(), 2000, true)))
	}
	return out, nil
}

// Version reports clang's and wasm-ld's first lines of --version.
func (t Toolchain) Version(ctx context.Context) (clang, ld string, err error) {
	c, err := t.run(ctx, "", false, t.Clang, "--version")
	if err != nil {
		return "", "", err
	}
	l, err := t.run(ctx, "", false, t.WasmLD, "--version")
	if err != nil {
		return "", "", err
	}
	firstLine := func(b []byte) string { s, _, _ := strings.Cut(strings.TrimSpace(string(b)), "\n"); return s }
	return firstLine(c), firstLine(l), nil
}

// Pinned tells whether the toolchain is the one the catalogue builds with.
func (t Toolchain) Pinned(ctx context.Context) error {
	clang, ld, err := t.Version(ctx)
	if err != nil {
		return err
	}
	if !strings.Contains(clang, "clang version "+BuildLLVM) || !strings.Contains(ld, BuildLLVM) {
		return fmt.Errorf("the catalogue builds with %s (LLVM %s); this is %q and %q", BuildToolchain, BuildLLVM, clang, ld)
	}
	return nil
}

// Build compiles the app in dir by the fixed recipe and packs it with
// dir/manifest.json. The code may include files of dir and the compiler's own
// headers, nothing else: that is checked before anything is compiled, and the
// errors of that check are not shown, since they could quote any file.
func Build(ctx context.Context, dir string, t Toolchain) ([]byte, error) {
	dir, err := filepath.Abs(dir)
	if err == nil {
		dir, err = filepath.EvalSymlinks(dir)
	}
	if err != nil {
		return nil, err
	}
	manifest, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return nil, errors.New("manifest.json is missing next to the code")
	}
	list, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var sources []string
	for _, e := range list {
		if e.Type().IsRegular() && strings.HasSuffix(e.Name(), ".c") {
			sources = append(sources, e.Name())
		}
	}
	slices.Sort(sources)
	if len(sources) == 0 {
		return nil, errors.New("no .c file next to manifest.json")
	}
	err = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !slices.Contains([]string{".c", ".h", ".inc", ".def"}, filepath.Ext(p)) {
			return err
		}
		raw, err := os.ReadFile(p)
		if err == nil && embedDirective.Match(raw) {
			err = fmt.Errorf("%s uses #embed: turn the data into a C array in a header", filepath.Base(p))
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	res, err := t.run(ctx, dir, false, t.Clang, "-print-resource-dir")
	if err != nil {
		return nil, err
	}
	resource, err := filepath.EvalSymlinks(strings.TrimSpace(string(res)))
	if err != nil {
		return nil, err
	}
	work, err := os.MkdirTemp("", "spellbound-build-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(work)

	objects := make([]string, len(sources))
	for i, src := range sources {
		deps, err := t.run(ctx, dir, true, t.Clang, slices.Concat(compileFlags, []string{"-M", src})...)
		if err != nil {
			return nil, fmt.Errorf("%s: the preprocessor failed (build it with sdk/build.sh to see why)", src)
		}
		for _, d := range makeDeps(string(deps)) {
			if !filepath.IsAbs(d) {
				d = filepath.Join(dir, d)
			}
			real, err := filepath.EvalSymlinks(d)
			if err != nil || !(within(real, dir) || within(real, resource)) {
				return nil, fmt.Errorf("%s includes a file from outside its directory: copy what it needs next to it", src)
			}
		}
		objects[i] = filepath.Join(work, fmt.Sprintf("%d.o", i))
		if _, err := t.run(ctx, dir, false, t.Clang, slices.Concat(compileFlags, []string{"-c", src, "-o", objects[i]})...); err != nil {
			return nil, err
		}
	}
	module := filepath.Join(work, "module.wasm")
	if _, err := t.run(ctx, work, false, t.WasmLD, slices.Concat(linkFlags, objects, []string{"-o", module})...); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(module)
	if err != nil {
		return nil, err
	}
	return Pack(raw, manifest)
}

func within(p, dir string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && filepath.IsLocal(rel)
}

// makeDeps reads the file names of a make rule as clang -M writes it.
func makeDeps(rule string) []string {
	rule = strings.ReplaceAll(strings.ReplaceAll(rule, "\\\r\n", " "), "\\\n", " ")
	_, rest, ok := strings.Cut(rule, ": ")
	if !ok {
		return nil
	}
	var out []string
	var cur strings.Builder
	for i := 0; i < len(rest); i++ {
		switch c := rest[i]; {
		case c == '\\' && i+1 < len(rest) && rest[i+1] == ' ':
			cur.WriteByte(' ')
			i++
		case c == '$' && i+1 < len(rest) && rest[i+1] == '$':
			cur.WriteByte('$')
			i++
		case c == ' ' || c == '\t' || c == '\n' || c == '\r':
			if cur.Len() > 0 {
				out = append(out, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteByte(c)
		}
	}
	if cur.Len() > 0 {
		out = append(out, cur.String())
	}
	return out
}
