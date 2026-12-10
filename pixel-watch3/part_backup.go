//go:build linux

package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
)

// Gate E backup helpers. Both commands open the partition O_RDONLY: they
// exist so a bit-exact copy of a stock partition can be taken and verified
// on the host before anything is ever flashed.

const partDumpChunk = 3072 // bytes per base64 line (4096 characters)

var partNameRE = regexp.MustCompile(`^[a-z0-9_]{1,36}$`)

func openPartitionRO(name string) (*os.File, int64, error) {
	if !partNameRE.MatchString(name) {
		return nil, 0, fmt.Errorf("invalid partition name %q", name)
	}
	dev := findBlockDeviceByPartname(name)
	if dev == "" {
		return nil, 0, fmt.Errorf("partition %s not found", name)
	}
	f, err := os.OpenFile(dev, os.O_RDONLY, 0)
	if err != nil {
		return nil, 0, err
	}
	size, err := f.Seek(0, io.SeekEnd)
	if err == nil {
		_, err = f.Seek(0, io.SeekStart)
	}
	if err != nil {
		f.Close()
		return nil, 0, err
	}
	return f, size, nil
}

func runDiagPartHash(out io.Writer, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: diag part-hash <partition> [...]")
	}
	for _, name := range args {
		f, size, err := openPartitionRO(name)
		if err != nil {
			fmt.Fprintf(out, "part-hash %s: %v\n", name, err)
			continue
		}
		h := sha256.New()
		n, err := io.Copy(h, f)
		f.Close()
		if err != nil {
			fmt.Fprintf(out, "part-hash %s: read: %v\n", name, err)
			continue
		}
		fmt.Fprintf(out, "PARTHASH %s size=%d read=%d sha256=%s\n", name, size, n, hex.EncodeToString(h.Sum(nil)))
	}
	return nil
}

// runDiagPartDump prints a byte range of a partition as base64 lines:
// "PD <offset> <base64>", then "PDEND <name> <offset> <length> <sha256>"
// for the range, so the host can rebuild and verify it.
func runDiagPartDump(out io.Writer, args []string) error {
	const usage = "usage: diag part-dump <partition> <offset> <length>"
	if len(args) != 3 {
		return errors.New(usage)
	}
	off, err1 := strconv.ParseInt(args[1], 0, 64)
	length, err2 := strconv.ParseInt(args[2], 0, 64)
	if err1 != nil || err2 != nil || off < 0 || length <= 0 || length > 64<<20 {
		return errors.New(usage)
	}
	f, size, err := openPartitionRO(args[0])
	if err != nil {
		return err
	}
	defer f.Close()
	if off+length > size {
		return fmt.Errorf("range %d+%d exceeds partition size %d", off, length, size)
	}
	h := sha256.New()
	buf := make([]byte, partDumpChunk)
	line := make([]byte, base64.StdEncoding.EncodedLen(partDumpChunk))
	for pos := off; pos < off+length; {
		n := int(min(int64(partDumpChunk), off+length-pos))
		if _, err := f.ReadAt(buf[:n], pos); err != nil {
			return fmt.Errorf("read at %d: %w", pos, err)
		}
		h.Write(buf[:n])
		enc := line[:base64.StdEncoding.EncodedLen(n)]
		base64.StdEncoding.Encode(enc, buf[:n])
		if _, err := fmt.Fprintf(out, "PD %d %s\n", pos, enc); err != nil {
			return err
		}
		pos += int64(n)
	}
	fmt.Fprintf(out, "PDEND %s %d %d %s\n", args[0], off, length, hex.EncodeToString(h.Sum(nil)))
	return nil
}
