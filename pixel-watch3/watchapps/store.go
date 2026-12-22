package watchapps

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"fiatjaf.com/nostr"
)

const (
	maxKeyBytes   = 64
	maxStoreBytes = 256 << 10 // of one app, keys included
	maxInstalled  = 64

	appFile  = "app.bundle" // as it came: the signed event and the module
	dataFile = "data.json"
)

// Store is the private storage of one app: keys and values, nothing else.
type Store struct {
	mu    sync.Mutex
	path  string // "" = in memory only
	data  map[string][]byte
	bytes int
	dirty bool
	write func(path string, data []byte, perm os.FileMode) error
}

// NewStore opens the storage kept at path, or one in memory for "".
func NewStore(path string, write func(string, []byte, os.FileMode) error) (*Store, error) {
	s := &Store{path: path, data: map[string][]byte{}, write: write}
	if path == "" {
		return s, nil
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err == nil {
		err = json.Unmarshal(raw, &s.data)
	}
	if err != nil {
		return nil, fmt.Errorf("app storage: %w", err)
	}
	for k, v := range s.data {
		s.bytes += len(k) + len(v)
	}
	return s, nil
}

func (s *Store) Get(key string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.data[key]
	return v, ok
}

// Set keeps a copy of value; false when the app's space is full.
func (s *Store) Set(key string, value []byte) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if key == "" || len(key) > maxKeyBytes {
		return false
	}
	size := s.bytes + len(key) + len(value)
	if old, ok := s.data[key]; ok {
		size -= len(key) + len(old)
	}
	if size > maxStoreBytes {
		return false
	}
	s.data[key], s.bytes, s.dirty = append([]byte{}, value...), size, true
	return true
}

func (s *Store) Delete(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if old, ok := s.data[key]; ok {
		s.bytes -= len(key) + len(old)
		delete(s.data, key)
		s.dirty = true
	}
}

func (s *Store) Dirty() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dirty && s.path != ""
}

// Save writes the storage if something changed.
func (s *Store) Save() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.dirty || s.path == "" {
		return nil
	}
	raw, err := json.Marshal(s.data)
	if err == nil {
		err = s.write(s.path, raw, 0o600)
	}
	s.dirty = err != nil
	return err
}

// ---- installed apps -----------------------------------------------------------

// Installed is an app on this watch.
type Installed struct {
	Manifest Manifest
	Author   nostr.PubKey
	Bytes    int
}

// Registry keeps the installed apps, one directory each.
type Registry struct {
	mu    sync.Mutex
	dir   string
	apps  map[string]Installed
	write func(path string, data []byte, perm os.FileMode) error
}

// OpenRegistry reads the apps installed in dir. One that no longer passes the
// checks is skipped and reported, and the others still work.
func OpenRegistry(dir string, write func(string, []byte, os.FileMode) error) (*Registry, error) {
	r := &Registry{dir: dir, apps: map[string]Installed{}, write: write}
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return r, nil
	}
	if err != nil {
		return r, err
	}
	var errs []error
	for _, e := range entries {
		if !e.IsDir() || !idPattern.MatchString(e.Name()) {
			continue
		}
		in, _, err := r.read(e.Name())
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", e.Name(), err))
			continue
		}
		r.apps[e.Name()] = in
	}
	return r, errors.Join(errs...)
}

func (r *Registry) read(id string) (Installed, []byte, error) {
	raw, err := os.ReadFile(filepath.Join(r.dir, id, appFile))
	if err != nil {
		return Installed{}, nil, err
	}
	ev, wasm, err := DecodeBundle(raw)
	if err != nil {
		return Installed{}, nil, err
	}
	m, err := VerifyAsset(ev, wasm)
	if err != nil {
		return Installed{}, nil, err
	}
	if m.ID != id {
		return Installed{}, nil, errors.New("installed under another app's name")
	}
	return Installed{Manifest: *m, Author: ev.PubKey, Bytes: len(wasm)}, wasm, nil
}

// List returns the installed apps by name.
func (r *Registry) List() []Installed {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Installed, 0, len(r.apps))
	for _, a := range r.apps {
		out = append(out, a)
	}
	slices.SortFunc(out, func(a, b Installed) int {
		if c := strings.Compare(strings.ToLower(a.Manifest.Name), strings.ToLower(b.Manifest.Name)); c != 0 {
			return c
		}
		return strings.Compare(a.Manifest.ID, b.Manifest.ID)
	})
	return out
}

// Get returns one installed app.
func (r *Registry) Get(id string) (Installed, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.apps[id]
	return a, ok
}

var (
	ErrOtherAuthor = errors.New("an app with this id by another author is installed: remove it first")
	ErrOlder       = errors.New("a newer version is installed")
)

// Install verifies a bundle and puts the app in place. An update must come
// from the author of the installed app and cannot go back to an older version.
// The app's storage stays.
func (r *Registry) Install(bundle []byte) (Installed, error) {
	ev, wasm, err := DecodeBundle(bundle)
	if err != nil {
		return Installed{}, err
	}
	m, err := VerifyAsset(ev, wasm)
	if err != nil {
		return Installed{}, err
	}
	if err := trial(context.Background(), wasm); err != nil {
		return Installed{}, err
	}
	in := Installed{Manifest: *m, Author: ev.PubKey, Bytes: len(wasm)}
	r.mu.Lock()
	defer r.mu.Unlock()
	dir := filepath.Join(r.dir, m.ID)
	if old, ok := r.apps[m.ID]; ok {
		if old.Author != in.Author {
			return Installed{}, ErrOtherAuthor
		}
		if CompareVersions(m.Version, old.Manifest.Version) < 0 {
			return Installed{}, ErrOlder
		}
	} else if len(r.apps) >= maxInstalled {
		return Installed{}, errors.New("too many apps installed")
	} else if err := os.Remove(filepath.Join(dir, dataFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		// Storage without a valid app next to it: nobody can tell whose it was,
		// so a new app does not get to read it.
		return Installed{}, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Installed{}, err
	}
	if err := r.write(filepath.Join(dir, appFile), bundle, 0o600); err != nil {
		return Installed{}, err
	}
	r.apps[m.ID] = in
	return in, nil
}

// Load returns the module and the storage of an installed app. The signature
// is checked again: the file may have changed on disk since it was installed.
func (r *Registry) Load(id string) ([]byte, *Store, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.apps[id]; !ok {
		return nil, nil, fmt.Errorf("app %q is not installed", id)
	}
	_, wasm, err := r.read(id)
	if err != nil {
		return nil, nil, err
	}
	kv, err := NewStore(filepath.Join(r.dir, id, dataFile), r.write)
	return wasm, kv, err
}

// Remove deletes an app and its storage.
func (r *Registry) Remove(id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.apps[id]; !ok {
		return fmt.Errorf("app %q is not installed", id)
	}
	// The id passed idPattern when it was installed: it is one plain directory
	// name, and the directory holds nothing but this app.
	if err := os.RemoveAll(filepath.Join(r.dir, id)); err != nil {
		return err
	}
	delete(r.apps, id)
	return nil
}
