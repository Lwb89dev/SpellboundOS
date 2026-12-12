//go:build linux

package main

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"sync"

	"golang.org/x/crypto/argon2"
)

// Secrets at rest: the NIP-46 client secret and the Wi-Fi passphrases used to
// be plain JSON on userdata. They are now sealed with AES-256-GCM under a key
// that is derived from
//
//   - identifiers of this very watch (SoC serial number and the eMMC CID),
//     which are not on userdata, and
//   - a random 32-byte salt kept next to the files (secrets/salt),
//
// stretched with Argon2id.
//
// What this protects: a copy of userdata (a backup, a disk image, a file taken
// off the partition, a `diag save`) is useless without the hardware it came
// from. What it does NOT protect: the watch itself. The bootloader is unlocked
// and the console is a root shell unless a passphrase is set, so whoever holds
// the watch can boot an image on it and derive the same key. There is no secure
// element and no keystore reachable from this userspace, so a stronger promise
// cannot be made. See docs/THREAT_MODEL.md.
//
// The file format is
//
//	"SBSV" | version (1) | mode (1) | nonce (12) | AES-GCM(ciphertext | tag)
//
// with the file name, the version and the mode as additional data, so a blob
// cannot be moved to another file name or have its mode flipped. Mode 1 is the
// hardware-bound key; mode 2 is the salt-only key used where no identifier can
// be read (host tests, QEMU). A mode 2 file is re-sealed as mode 1 the next
// time it is loaded on real hardware.
const (
	secretMagic      = "SBSV"
	secretVersion    = 1
	secretModeHW     = 1
	secretModeSalt   = 2
	secretHeaderLen  = len(secretMagic) + 2
	secretNonceLen   = 12
	secretSaltFile   = "secrets/salt"
	secretSaltLen    = 32
	secretArgonTime  = 3
	secretArgonMem   = 16 * 1024 // KiB
	secretArgonLanes = 1
)

// secretHardwareFiles are read for the device-bound part of the key. Missing
// files are skipped; if none can be read the salt-only mode is used. A variable
// so tests can point it at fixtures.
var secretHardwareFiles = []string{
	"/sys/devices/soc0/serial_number",
	"/sys/block/mmcblk0/device/cid",
	"/sys/block/mmcblk0/device/serial",
}

var secretKeyCache sync.Map // "dir\x00mode\x00fingerprint" -> []byte

// secretHardwareID returns the hardware-bound input of the key: the
// concatenated identifiers, length-prefixed so they cannot run into each other.
// ok is false when none of them could be read.
func secretHardwareID() (id []byte, ok bool) {
	var buf bytes.Buffer
	for _, path := range secretHardwareFiles {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		raw = bytes.TrimSpace(raw)
		if len(raw) == 0 {
			continue
		}
		buf.WriteByte(byte(len(raw)))
		buf.Write(raw)
		ok = true
	}
	return buf.Bytes(), ok
}

// secretSalt returns the salt of a state directory, creating it on first use.
func secretSalt(dir string) ([]byte, error) {
	path := filepath.Join(dir, secretSaltFile)
	if raw, err := os.ReadFile(path); err == nil && len(raw) == secretSaltLen {
		return raw, nil
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	salt := make([]byte, secretSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if err := atomicWriteFile(path, salt, 0o600); err != nil {
		return nil, err
	}
	return salt, nil
}

// secretKey derives the 32-byte key for a state directory and mode.
func secretKey(dir string, mode byte) ([]byte, error) {
	salt, err := secretSalt(dir)
	if err != nil {
		return nil, err
	}
	material := []byte("spellbound secrets v1")
	if mode == secretModeHW {
		hw, ok := secretHardwareID()
		if !ok {
			return nil, errors.New("no hardware identifier is readable")
		}
		material = append(material, hw...)
	}
	fp := sha256.Sum256(append(append([]byte{mode}, salt...), material...))
	cacheKey := dir + "\x00" + string(fp[:])
	if k, ok := secretKeyCache.Load(cacheKey); ok {
		return k.([]byte), nil
	}
	key := argon2.IDKey(material, salt, secretArgonTime, secretArgonMem, secretArgonLanes, 32)
	secretKeyCache.Store(cacheKey, key)
	return key, nil
}

func secretAEAD(dir string, mode byte) (cipher.AEAD, error) {
	key, err := secretKey(dir, mode)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func secretAAD(name string, mode byte) []byte {
	return append([]byte(secretMagic+string([]byte{secretVersion, mode})), name...)
}

// sealSecret encrypts plain for the file called name in dir. The hardware-bound
// key is used whenever an identifier can be read.
func sealSecret(dir, name string, plain []byte) ([]byte, error) {
	mode := byte(secretModeHW)
	if _, ok := secretHardwareID(); !ok {
		mode = secretModeSalt
	}
	aead, err := secretAEAD(dir, mode)
	if err != nil {
		return nil, err
	}
	out := make([]byte, secretHeaderLen+secretNonceLen, secretHeaderLen+secretNonceLen+len(plain)+aead.Overhead())
	copy(out, secretMagic)
	out[len(secretMagic)] = secretVersion
	out[len(secretMagic)+1] = mode
	if _, err := rand.Read(out[secretHeaderLen:]); err != nil {
		return nil, err
	}
	return aead.Seal(out, out[secretHeaderLen:secretHeaderLen+secretNonceLen], plain, secretAAD(name, mode)), nil
}

// openSecret returns the plain text of a stored file. upgrade is true when the
// caller should write the file again: it was plain JSON from before the secrets
// were sealed, or it was sealed with the weaker salt-only key.
func openSecret(dir, name string, raw []byte) (plain []byte, upgrade bool, err error) {
	if !bytes.HasPrefix(raw, []byte(secretMagic)) {
		// Files written before the secrets were sealed are plain JSON.
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') {
			return raw, true, nil
		}
		return nil, false, errors.New("unrecognised secrets file")
	}
	if len(raw) < secretHeaderLen+secretNonceLen+16 || raw[len(secretMagic)] != secretVersion {
		return nil, false, errors.New("unsupported secrets file version")
	}
	mode := raw[len(secretMagic)+1]
	if mode != secretModeHW && mode != secretModeSalt {
		return nil, false, errors.New("unknown secrets key mode")
	}
	aead, err := secretAEAD(dir, mode)
	if err != nil {
		return nil, false, err
	}
	nonce := raw[secretHeaderLen : secretHeaderLen+secretNonceLen]
	plain, err = aead.Open(nil, nonce, raw[secretHeaderLen+secretNonceLen:], secretAAD(name, mode))
	if err != nil {
		return nil, false, errors.New("secrets file does not authenticate (other watch, other salt, or damaged)")
	}
	if mode == secretModeSalt {
		if _, ok := secretHardwareID(); ok {
			upgrade = true
		}
	}
	return plain, upgrade, nil
}

// writeSecretFile seals plain and stores it atomically as dir/name.
func writeSecretFile(dir, name string, plain []byte) error {
	sealed, err := sealSecret(dir, name, plain)
	if err != nil {
		return err
	}
	return atomicWriteFile(filepath.Join(dir, name), sealed, 0o600)
}
