// Package updatesig is the signed description of a SpellboundOS image: what
// the watch asks for before it writes one, and what the release tool makes.
package updatesig

import (
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
)

// MaxImageBytes is the size of boot_a and boot_b on the Pixel Watch 3.
const MaxImageBytes = 64 << 20

// Manifest describes one image. Everything but the notes is signed.
type Manifest struct {
	SchemaVersion int    `json:"schema_version"`
	Version       string `json:"version"`
	VersionCode   uint32 `json:"version_code"`
	Board         string `json:"board"`          // e.g. "sol", "helios", "selene", "luna"
	MinBootloader string `json:"min_bootloader"` // e.g. "seluna-5.28-15165501"
	ImageSHA256   string `json:"image_sha256"`
	ImageSize     int64  `json:"image_size"`
	ReleaseNotes  string `json:"release_notes,omitempty"`
	SignatureHex  string `json:"signature_hex"`
}

func (m Manifest) signed() []byte {
	return []byte(fmt.Sprintf("spellbound-update-v%d|%s|%d|%s|%s|%s|%d",
		m.SchemaVersion,
		strings.TrimSpace(m.Version),
		m.VersionCode,
		strings.ToLower(strings.TrimSpace(m.Board)),
		strings.TrimSpace(m.MinBootloader),
		strings.ToLower(strings.TrimSpace(m.ImageSHA256)),
		m.ImageSize,
	))
}

// Sign returns the manifest with its signature.
func Sign(m Manifest, key ed25519.PrivateKey) Manifest {
	m.SignatureHex = hex.EncodeToString(ed25519.Sign(key, m.signed()))
	return m
}

// Verify checks the fields and the signature.
func Verify(m Manifest, pub ed25519.PublicKey) error {
	if len(pub) != ed25519.PublicKeySize {
		return errors.New("invalid Ed25519 public key length")
	}
	// A bar in a field would let two manifests share one signed text.
	if strings.Contains(m.Version+m.Board+m.MinBootloader, "|") ||
		m.SchemaVersion != 1 || strings.TrimSpace(m.Version) == "" || m.VersionCode == 0 ||
		strings.TrimSpace(m.Board) == "" || len(m.ImageSHA256) != 64 ||
		m.ImageSize <= 0 || m.ImageSize > MaxImageBytes {
		return errors.New("malformed update manifest fields")
	}
	sig, err := hex.DecodeString(strings.TrimSpace(m.SignatureHex))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return errors.New("invalid Ed25519 signature encoding")
	}
	if !ed25519.Verify(pub, m.signed(), sig) {
		return errors.New("Ed25519 update manifest signature verification failed")
	}
	return nil
}

// ParsePublicKey reads the key file: comment lines with '#', then the key in
// hex. No key at all is not an error, it is a build that takes no updates.
func ParsePublicKey(text string) (ed25519.PublicKey, error) {
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		key, err := hex.DecodeString(line)
		if err != nil || len(key) != ed25519.PublicKeySize {
			return nil, errors.New("the update key file holds no Ed25519 public key")
		}
		return key, nil
	}
	return nil, nil
}
