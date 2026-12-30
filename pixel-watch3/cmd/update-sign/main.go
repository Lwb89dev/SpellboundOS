// Command update-sign makes the key that signs SpellboundOS images and signs
// one. The owner runs it: the private key stays in a file outside the
// repository, and is never printed.
//
//	update-sign keygen <private key file> [public key file, default update_key.pub]
//	update-sign sign <private key file> <vNN> <image> <update.json to write>
//	update-sign verify <public key file> <image> <update.json>
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"dev.spellboundfit/watch/updatesig"
)

const (
	board         = "sol"
	minBootloader = "seluna-5.28-15165501"
)

var versionRE = regexp.MustCompile(`^v([1-9][0-9]{0,5})$`)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "update-sign:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	switch {
	case len(args) >= 2 && len(args) <= 3 && args[0] == "keygen":
		public := "update_key.pub"
		if len(args) == 3 {
			public = args[2]
		}
		return keygen(args[1], public)
	case len(args) == 5 && args[0] == "sign":
		return sign(args[1], args[2], args[3], args[4])
	case len(args) == 4 && args[0] == "verify":
		return verify(args[1], args[2], args[3])
	}
	return errors.New("usage: update-sign keygen <private file> [public file] | sign <private file> <vNN> <image> <update.json> | verify <public file> <image> <update.json>")
}

// insideRepository says whether a file would lie in a git working tree.
func insideRepository(path string) bool {
	abs, err := filepath.Abs(path)
	if err != nil {
		return true
	}
	dir := filepath.Dir(abs)
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return true
		}
		up := filepath.Dir(dir)
		if up == dir {
			return false
		}
		dir = up
	}
}

func keygen(private, public string) error {
	if insideRepository(private) {
		return errors.New("keep the private key outside any git repository")
	}
	old, err := os.ReadFile(public)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if key, err := updatesig.ParsePublicKey(string(old)); err != nil || key != nil {
		return fmt.Errorf("%s already holds a key: watches that have it would refuse updates signed with another", public)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(private, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(hex.EncodeToString(priv.Seed()) + "\n"); err != nil {
		f.Close()
		return err
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := os.WriteFile(public, []byte(strings.TrimRight(string(old), "\n")+"\n"+hex.EncodeToString(pub)+"\n"), 0o644); err != nil {
		return err
	}
	fmt.Println("Private key written. Keep a copy somewhere safe: without it no watch takes another update over Bluetooth.")
	fmt.Println("Public key added to", public)
	return nil
}

func describe(version, image string) (updatesig.Manifest, error) {
	m := versionRE.FindStringSubmatch(version)
	if m == nil {
		return updatesig.Manifest{}, errors.New("the version must look like v90")
	}
	code, _ := strconv.Atoi(m[1])
	raw, err := os.ReadFile(image)
	if err != nil {
		return updatesig.Manifest{}, err
	}
	if len(raw) > updatesig.MaxImageBytes || !strings.HasPrefix(string(raw[:min(8, len(raw))]), "ANDROID!") {
		return updatesig.Manifest{}, errors.New("not a boot image")
	}
	// The image must be what it says, or the watch would ask for it for ever.
	if !strings.Contains(string(raw), "spellbound@spellboundos") {
		return updatesig.Manifest{}, errors.New("not a SpellboundOS image")
	}
	sum := sha256.Sum256(raw)
	return updatesig.Manifest{SchemaVersion: 1, Version: version, VersionCode: uint32(code), Board: board,
		MinBootloader: minBootloader, ImageSHA256: hex.EncodeToString(sum[:]), ImageSize: int64(len(raw))}, nil
}

func sign(private, version, image, out string) error {
	raw, err := os.ReadFile(private)
	if err != nil {
		return err
	}
	seed, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return errors.New("the private key file holds no key")
	}
	m, err := describe(version, image)
	if err != nil {
		return err
	}
	text, err := json.MarshalIndent(updatesig.Sign(m, ed25519.NewKeyFromSeed(seed)), "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(out, append(text, '\n'), 0o644); err != nil {
		return err
	}
	fmt.Printf("%s: %s, %d bytes, SHA-256 %s\n", out, version, m.ImageSize, m.ImageSHA256)
	return nil
}

func verify(public, image, manifest string) error {
	text, err := os.ReadFile(public)
	if err != nil {
		return err
	}
	key, err := updatesig.ParsePublicKey(string(text))
	if err != nil {
		return err
	}
	raw, err := os.ReadFile(manifest)
	if err != nil {
		return err
	}
	var m updatesig.Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return err
	}
	if err := updatesig.Verify(m, key); err != nil {
		return err
	}
	want, err := describe(m.Version, image)
	if err != nil {
		return err
	}
	if want.VersionCode != m.VersionCode || want.ImageSHA256 != strings.ToLower(m.ImageSHA256) || want.ImageSize != m.ImageSize || want.Board != m.Board {
		return errors.New("update.json is about another image")
	}
	fmt.Println("ok:", m.Version)
	return nil
}
