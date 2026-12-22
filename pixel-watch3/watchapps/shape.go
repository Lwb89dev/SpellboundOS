package watchapps

// The shape of a module, read before anything compiles it. wazero accepts a
// table of 134 million entries, allocated when the app starts, and a function
// with four billion locals: a few bytes of a module that would take the whole
// memory of the watch, where apps run inside PID 1. So the counts that cost
// memory or compile time are bounded here, far above what a real app needs.

import (
	"encoding/binary"
	"errors"
	"fmt"
)

const (
	maxTypes         = 4096
	maxImports       = 128
	maxFunctions     = 16384
	maxTables        = 4
	maxTableElems    = 65536
	maxGlobals       = 4096
	maxExports       = 1024
	maxSegments      = 4096
	maxFunctionBytes = 512 << 10
	maxLocals        = 50000 // of one function
	maxLocalDecls    = 1024
)

type shapeReader struct {
	b  []byte
	at int
}

var errShape = errors.New("damaged WebAssembly module")

func (r *shapeReader) u32() (uint32, error) {
	v, n := binary.Uvarint(r.b[r.at:])
	if n <= 0 || n > 5 || v > 0xffffffff {
		return 0, errShape
	}
	r.at += n
	return uint32(v), nil
}

func (r *shapeReader) byte() (byte, error) {
	if r.at >= len(r.b) {
		return 0, errShape
	}
	r.at++
	return r.b[r.at-1], nil
}

func (r *shapeReader) skip(n uint32) error {
	if uint64(n) > uint64(len(r.b)-r.at) {
		return errShape
	}
	r.at += int(n)
	return nil
}

func (r *shapeReader) name() error {
	n, err := r.u32()
	if err == nil {
		err = r.skip(n)
	}
	return err
}

// limits reads a limits type and returns its minimum and maximum (-1: none).
// Shared and 64-bit limits are refused: the watch offers neither.
func (r *shapeReader) limits() (uint32, int64, error) {
	flag, err := r.byte()
	if err != nil {
		return 0, 0, err
	}
	if flag > 1 {
		return 0, 0, errors.New("shared or 64-bit memories and tables are not allowed")
	}
	lo, err := r.u32()
	if err != nil || flag == 0 {
		return lo, -1, err
	}
	hi, err := r.u32()
	return lo, int64(hi), err
}

func (r *shapeReader) table() error {
	switch t, err := r.byte(); {
	case err != nil:
		return err
	case t != 0x70 && t != 0x6f: // funcref, externref
		return errors.New("only funcref and externref tables are allowed")
	}
	lo, hi, err := r.limits()
	switch {
	case err != nil:
		return err
	case hi < 0 || hi > maxTableElems || int64(lo) > hi:
		return fmt.Errorf("a table must declare its maximum, at most %d entries", maxTableElems)
	}
	return nil
}

func (r *shapeReader) memory() error {
	lo, _, err := r.limits()
	if err == nil && lo > maxMemoryPages {
		err = fmt.Errorf("the memory starts larger than %d MiB", maxMemoryPages/16)
	}
	return err
}

// count reads the length of a section's vector and bounds it.
func (r *shapeReader) count(limit uint32, what string) (uint32, error) {
	n, err := r.u32()
	if err == nil && n > limit {
		err = fmt.Errorf("more than %d %s", limit, what)
	}
	return n, err
}

// checkShape bounds what costs memory or time before a module is compiled.
func checkShape(wasm []byte) error {
	secs, err := sections(wasm)
	if err != nil {
		return err
	}
	tables := 0
	for _, s := range secs {
		if s.id == 0 {
			continue // custom: only names, nothing runs
		}
		r := &shapeReader{b: wasm[:s.end], at: s.start + 1}
		if _, err := r.u32(); err != nil { // the size, which sections() checked
			return err
		}
		switch s.id {
		case 1:
			_, err = r.count(maxTypes, "types")
		case 2:
			n, err2 := r.count(maxImports, "imports")
			err = err2
			for i := uint32(0); err == nil && i < n; i++ {
				if err = r.name(); err == nil {
					err = r.name()
				}
				var kind byte
				if err == nil {
					kind, err = r.byte()
				}
				if err != nil {
					break
				}
				switch kind {
				case 0:
					_, err = r.u32()
				case 1:
					tables++
					err = r.table()
				case 2:
					err = r.memory()
				case 3:
					err = r.skip(2) // value type and mutability
				default:
					err = errors.New("the module imports something the watch does not have")
				}
			}
		case 3:
			_, err = r.count(maxFunctions, "functions")
		case 4:
			n, err2 := r.count(maxTables, "tables")
			err = err2
			for i := uint32(0); err == nil && i < n; i++ {
				tables++
				err = r.table()
			}
		case 5:
			n, err2 := r.count(1, "memories")
			err = err2
			if err == nil && n == 1 {
				err = r.memory()
			}
		case 6:
			_, err = r.count(maxGlobals, "globals")
		case 7:
			_, err = r.count(maxExports, "exports")
		case 8, 12: // start function, data count
		case 9:
			_, err = r.count(maxSegments, "element segments")
		case 10:
			err = checkCode(r)
		case 11:
			_, err = r.count(maxSegments, "data segments")
		default:
			err = fmt.Errorf("section %d is not allowed", s.id)
		}
		if err != nil {
			return err
		}
	}
	if tables > maxTables {
		return fmt.Errorf("more than %d tables", maxTables)
	}
	return nil
}

// checkCode bounds the size and the locals of every function body.
func checkCode(r *shapeReader) error {
	n, err := r.count(maxFunctions, "functions")
	for i := uint32(0); err == nil && i < n; i++ {
		var size uint32
		if size, err = r.u32(); err != nil {
			break
		}
		if size > maxFunctionBytes {
			return fmt.Errorf("a function is larger than %d KiB", maxFunctionBytes>>10)
		}
		end := r.at + int(size)
		if end > len(r.b) {
			return errShape
		}
		body := &shapeReader{b: r.b[:end], at: r.at}
		decls, err := body.count(maxLocalDecls, "groups of locals in a function")
		if err != nil {
			return err
		}
		total := uint64(0)
		for j := uint32(0); j < decls; j++ {
			c, err := body.u32()
			if err != nil {
				return err
			}
			t, err := body.byte()
			if err != nil {
				return err
			}
			// i32 i64 f32 f64 v128 funcref externref; no typed references.
			if t != 0x7f && t != 0x7e && t != 0x7d && t != 0x7c && t != 0x7b && t != 0x70 && t != 0x6f {
				return errors.New("a function has locals of a type the watch does not run")
			}
			if total += uint64(c); total > maxLocals {
				return fmt.Errorf("a function has more than %d locals", maxLocals)
			}
		}
		r.at = end
	}
	return err
}
