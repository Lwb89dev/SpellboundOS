//go:build linux

package main

import "errors"

// A QR code encoder (ISO/IEC 18004, model 2) for the onboarding screen, which
// shows the link to the phone app. Byte mode, error correction level M,
// versions 1 to 10 (up to 213 bytes): enough for a URL, and nothing to vendor.
// Layout and masking follow the standard; the tests read the result back with
// zbarimg when it is installed.

// qrCode is the module grid; true is dark. Size is 17 + 4·version.
type qrCode struct {
	size    int
	modules [][]bool
	fn      [][]bool // function patterns, never masked
}

// Level M, versions 1..10: error-correction codewords per block, and the data
// codewords of the blocks of group 1 and group 2 (count × length).
var qrLevelM = [11]struct{ ec, n1, d1, n2, d2 int }{
	{},
	{10, 1, 16, 0, 0},
	{16, 1, 28, 0, 0},
	{26, 1, 44, 0, 0},
	{18, 2, 32, 0, 0},
	{24, 2, 43, 0, 0},
	{16, 4, 27, 0, 0},
	{18, 4, 31, 0, 0},
	{22, 2, 38, 2, 39},
	{22, 3, 36, 2, 37},
	{26, 4, 43, 1, 44},
}

var qrAlign = [11][]int{nil, nil, {6, 18}, {6, 22}, {6, 26}, {6, 30}, {6, 34}, {6, 22, 38}, {6, 24, 42}, {6, 26, 46}, {6, 28, 50}}

var qrVersionBits = [11]int{7: 0x07C94, 8: 0x085BC, 9: 0x09A99, 10: 0x0A4D3}

// errQRTooLong: the text does not fit in version 10 at level M.
var errQRTooLong = errors.New("qr: text too long")

func encodeQR(text string) (*qrCode, error) {
	data := []byte(text)
	version := 0
	for v := 1; v <= 10; v++ {
		l := qrLevelM[v]
		capacity := l.n1*l.d1 + l.n2*l.d2
		countBits := 8
		if v >= 10 {
			countBits = 16
		}
		if 4+countBits+8*len(data) <= 8*capacity {
			version = v
			break
		}
	}
	if version == 0 {
		return nil, errQRTooLong
	}
	l := qrLevelM[version]
	capacity := l.n1*l.d1 + l.n2*l.d2

	// Bit stream: mode, count, bytes, terminator, padding.
	var bits []bool
	put := func(v, n int) {
		for i := n - 1; i >= 0; i-- {
			bits = append(bits, (v>>i)&1 == 1)
		}
	}
	put(0b0100, 4)
	if version >= 10 {
		put(len(data), 16)
	} else {
		put(len(data), 8)
	}
	for _, b := range data {
		put(int(b), 8)
	}
	put(0, min(4, 8*capacity-len(bits)))
	for len(bits)%8 != 0 {
		bits = append(bits, false)
	}
	codewords := make([]byte, 0, capacity)
	for i := 0; i < len(bits); i += 8 {
		var b byte
		for j := 0; j < 8; j++ {
			if bits[i+j] {
				b |= 1 << (7 - j)
			}
		}
		codewords = append(codewords, b)
	}
	for pad := byte(0xEC); len(codewords) < capacity; pad ^= 0xEC ^ 0x11 {
		codewords = append(codewords, pad)
	}

	// Blocks, error correction, interleaving.
	var blocks, ecs [][]byte
	at := 0
	for i := 0; i < l.n1+l.n2; i++ {
		n := l.d1
		if i >= l.n1 {
			n = l.d2
		}
		blk := codewords[at : at+n]
		at += n
		blocks = append(blocks, blk)
		ecs = append(ecs, qrRemainder(blk, l.ec))
	}
	var final []byte
	for i := 0; i < max(l.d1, l.d2); i++ {
		for _, blk := range blocks {
			if i < len(blk) {
				final = append(final, blk[i])
			}
		}
	}
	for i := 0; i < l.ec; i++ {
		for _, ec := range ecs {
			final = append(final, ec[i])
		}
	}

	q := newQRGrid(version)
	q.placeData(final)
	best, bestScore := 0, -1
	for mask := 0; mask < 8; mask++ {
		q.applyMask(mask)
		q.drawFormat(mask)
		if s := q.penalty(); bestScore < 0 || s < bestScore {
			best, bestScore = mask, s
		}
		q.applyMask(mask) // undo
	}
	q.applyMask(best)
	q.drawFormat(best)
	return q, nil
}

func newQRGrid(version int) *qrCode {
	size := 17 + 4*version
	q := &qrCode{size: size, modules: make([][]bool, size), fn: make([][]bool, size)}
	for y := range q.modules {
		q.modules[y] = make([]bool, size)
		q.fn[y] = make([]bool, size)
	}
	// Timing patterns.
	for i := 0; i < size; i++ {
		q.set(6, i, i%2 == 0)
		q.set(i, 6, i%2 == 0)
	}
	// Finder patterns with their separators.
	for _, c := range [][2]int{{3, 3}, {size - 4, 3}, {3, size - 4}} {
		for dy := -4; dy <= 4; dy++ {
			for dx := -4; dx <= 4; dx++ {
				x, y := c[0]+dx, c[1]+dy
				if x < 0 || y < 0 || x >= size || y >= size {
					continue
				}
				d := max(abs(dx), abs(dy))
				q.set(x, y, d != 2 && d != 4)
			}
		}
	}
	// Alignment patterns, except where they would overlap a finder.
	pos := qrAlign[version]
	for i, ay := range pos {
		for j, ax := range pos {
			if (i == 0 && j == 0) || (i == 0 && j == len(pos)-1) || (i == len(pos)-1 && j == 0) {
				continue
			}
			for dy := -2; dy <= 2; dy++ {
				for dx := -2; dx <= 2; dx++ {
					q.set(ax+dx, ay+dy, max(abs(dx), abs(dy)) != 1)
				}
			}
		}
	}
	// Reserve the format areas (filled for real by drawFormat) and the dark module.
	q.drawFormat(0)
	if version >= 7 {
		bits := qrVersionBits[version]
		for i := 0; i < 18; i++ {
			dark := (bits>>i)&1 == 1
			a, b := size-11+i%3, i/3
			q.set(a, b, dark)
			q.set(b, a, dark)
		}
	}
	return q
}

// set marks a function module at column x, row y.
func (q *qrCode) set(x, y int, dark bool) {
	q.modules[y][x] = dark
	q.fn[y][x] = true
}

func (q *qrCode) drawFormat(mask int) {
	data := 0<<3 | mask // level M is 00
	rem := data
	for i := 0; i < 10; i++ {
		rem = (rem << 1) ^ ((rem >> 9) * 0x537)
	}
	bits := (data<<10 | rem) ^ 0x5412
	bit := func(i int) bool { return (bits>>i)&1 == 1 }
	for i := 0; i <= 5; i++ {
		q.set(8, i, bit(i))
	}
	q.set(8, 7, bit(6))
	q.set(8, 8, bit(7))
	q.set(7, 8, bit(8))
	for i := 9; i < 15; i++ {
		q.set(14-i, 8, bit(i))
	}
	for i := 0; i < 8; i++ {
		q.set(q.size-1-i, 8, bit(i))
	}
	for i := 8; i < 15; i++ {
		q.set(8, q.size-15+i, bit(i))
	}
	q.set(8, q.size-8, true)
}

func (q *qrCode) placeData(data []byte) {
	i := 0
	for right := q.size - 1; right >= 1; right -= 2 {
		if right == 6 {
			right = 5
		}
		for vert := 0; vert < q.size; vert++ {
			for j := 0; j < 2; j++ {
				x := right - j
				y := vert
				if (right+1)&2 == 0 {
					y = q.size - 1 - vert
				}
				if !q.fn[y][x] && i < len(data)*8 {
					q.modules[y][x] = (data[i>>3]>>(7-i&7))&1 == 1
					i++
				}
			}
		}
	}
}

func (q *qrCode) applyMask(mask int) {
	for y := 0; y < q.size; y++ {
		for x := 0; x < q.size; x++ {
			if q.fn[y][x] {
				continue
			}
			var flip bool
			switch mask {
			case 0:
				flip = (x+y)%2 == 0
			case 1:
				flip = y%2 == 0
			case 2:
				flip = x%3 == 0
			case 3:
				flip = (x+y)%3 == 0
			case 4:
				flip = (x/3+y/2)%2 == 0
			case 5:
				flip = x*y%2+x*y%3 == 0
			case 6:
				flip = (x*y%2+x*y%3)%2 == 0
			case 7:
				flip = ((x+y)%2+x*y%3)%2 == 0
			}
			if flip {
				q.modules[y][x] = !q.modules[y][x]
			}
		}
	}
}

// penalty scores a masked grid by the four rules of the standard; lower is better.
func (q *qrCode) penalty() int {
	n := q.size
	at := func(x, y int, rows bool) bool {
		if rows {
			return q.modules[y][x]
		}
		return q.modules[x][y]
	}
	score := 0
	for _, rows := range []bool{true, false} {
		for y := 0; y < n; y++ {
			run := 1
			for x := 1; x <= n; x++ {
				if x < n && at(x, y, rows) == at(x-1, y, rows) {
					run++
					continue
				}
				if run >= 5 {
					score += 3 + run - 5
				}
				run = 1
			}
			// 1:1:3:1:1 with four light modules on one side.
			for x := 0; x+7 <= n; x++ {
				if at(x, y, rows) && !at(x+1, y, rows) && at(x+2, y, rows) && at(x+3, y, rows) && at(x+4, y, rows) && !at(x+5, y, rows) && at(x+6, y, rows) {
					light := func(from, to int) bool {
						for k := from; k < to; k++ {
							if k >= 0 && k < n && at(k, y, rows) {
								return false
							}
						}
						return true
					}
					if light(x-4, x) || light(x+7, x+11) {
						score += 40
					}
				}
			}
		}
	}
	dark := 0
	for y := 0; y < n; y++ {
		for x := 0; x < n; x++ {
			if q.modules[y][x] {
				dark++
			}
			if x+1 < n && y+1 < n {
				c := q.modules[y][x]
				if q.modules[y][x+1] == c && q.modules[y+1][x] == c && q.modules[y+1][x+1] == c {
					score += 3
				}
			}
		}
	}
	pct := dark * 100 / (n * n)
	score += 10 * (abs(pct-50) / 5)
	return score
}

// qrRemainder is the Reed-Solomon error correction of one block, GF(256)
// with the polynomial 0x11D and generator roots α^0..α^(degree-1).
func qrRemainder(data []byte, degree int) []byte {
	gen := make([]byte, degree)
	gen[degree-1] = 1
	root := byte(1)
	for i := 0; i < degree; i++ {
		for j := 0; j < degree; j++ {
			gen[j] = qrMul(gen[j], root)
			if j+1 < degree {
				gen[j] ^= gen[j+1]
			}
		}
		root = qrMul(root, 2)
	}
	out := make([]byte, degree)
	for _, b := range data {
		factor := b ^ out[0]
		copy(out, out[1:])
		out[degree-1] = 0
		for i := range out {
			out[i] ^= qrMul(gen[i], factor)
		}
	}
	return out
}

func qrMul(x, y byte) byte {
	z := 0
	for i := 7; i >= 0; i-- {
		z = (z << 1) ^ ((z >> 7) * 0x11D)
		z ^= int((y>>i)&1) * int(x)
	}
	return byte(z)
}
