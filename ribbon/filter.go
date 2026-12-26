package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math/bits"
	"os"
	"path/filepath"
)

type key [20]byte

func (k key) prefix() int { return int(k[0])<<12 | int(k[1])<<4 | int(k[2])>>4 }

type filter struct {
	Prefix int
	Seed   uint32
	Tag    string
	Count  int
	Cells  []uint32
	Width  int `json:"-"`
}

// Standard Ribbon: one contiguous 64-bit band of coefficients per equation.
// Independent portions of the digest choose the start, coefficients and RHS.
func (f filter) equation(k key) (int, uint64, uint32) {
	var input [24]byte
	copy(input[:], k[:])
	binary.LittleEndian.PutUint32(input[20:], f.Seed)
	d := sha256.Sum256(input[:])
	le := binary.LittleEndian
	return int(le.Uint64(d[:]) % uint64(len(f.Cells)-63)), le.Uint64(d[8:]) | 1, le.Uint32(d[16:])
}
func (f filter) xor(i int, mask uint64) uint32 {
	var v uint32
	for mask != 0 {
		v ^= f.Cells[i+bits.TrailingZeros64(mask)]
		mask &= mask - 1
	}
	return v
}
func (f filter) has(k key) bool {
	i, m, v := f.equation(k)
	return (f.xor(i, m)^v)&(^uint32(0)>>(32-f.Width)) == 0
}

func build(keys []key, tag string) (filter, error) {
	return buildWidth(keys, tag, 32)
}
func buildWidth(keys []key, tag string, width int) (filter, error) {
	if !validWidth(width) {
		return filter{}, errors.New("invalid filter width")
	}
	if len(keys) == 0 {
		return filter{}, errors.New("empty prefix")
	}
	f := filter{Width: width, Prefix: keys[0].prefix(), Tag: tag, Count: len(keys)}
retry:
	for seed := 0; seed < 64; seed++ {
		// Retry rank-deficient systems, increasing space for difficult ranges.
		n := len(keys)*(115+5*(seed/8))/100 + 64
		f.Seed = uint32(seed)
		f.Cells = make([]uint32, n)
		bands := make([]uint64, n)
		for _, k := range keys {
			i, m, v := f.equation(k)
			for bands[i] != 0 {
				m ^= bands[i]
				v ^= f.Cells[i]
				if m == 0 {
					continue retry
				}
				shift := bits.TrailingZeros64(m)
				i += shift
				m >>= shift
			}
			bands[i] = m
			f.Cells[i] = v
		}
		// Back substitute. Free variables are zero.
		for i := n - 1; i >= 0; i-- {
			f.Cells[i] ^= f.xor(i, bands[i]&^1)
		}
		for _, k := range keys {
			if k.prefix() != f.Prefix || !f.has(k) {
				return filter{}, errors.New("filter verification failed")
			}
		}
		return f, nil
	}
	return filter{}, errors.New("rank deficient")
}

func file(dir string, p int) string { return filepath.Join(dir, fmt.Sprintf("%03X/%05X.r32", p>>8, p)) }

// Header JSON without cells, newline, little-endian cells. Bind the prefix
// and format to the checksum so misplaced files cannot cause false negatives.
func (f filter) encode() []byte {
	cells := f.Cells
	f.Cells = nil
	h, _ := json.Marshal(f)
	b := append([]byte(fmt.Sprintf("R%dv1 ", f.Width)), h...)
	b = append(b, '\n')
	for _, v := range cells {
		var raw [4]byte
		binary.LittleEndian.PutUint32(raw[:], v)
		b = append(b, raw[:f.Width/8]...)
	}
	sum := sha256.Sum256(b)
	return append(b, sum[:]...)
}
func validWidth(n int) bool { return n == 16 || n == 24 || n == 32 }

// The original .r32 path stays stable across atomic width changes.
// The checksummed magic identifies the actual number of bits per cell.
func decodeHeader(b []byte, p int) (filter, []byte, error) {
	var f filter
	bad := errors.New("invalid filter")
	if len(b) < 38 {
		return f, nil, bad
	}
	body := b[:len(b)-32]
	sum := sha256.Sum256(body)
	if !bytes.Equal(sum[:], b[len(body):]) {
		return f, nil, bad
	}
	switch string(body[:6]) {
	case "R16v1 ":
		f.Width = 16
	case "R24v1 ":
		f.Width = 24
	case "R32v1 ":
		f.Width = 32
	default:
		return f, nil, bad
	}
	stride := f.Width / 8
	header, cells, ok := bytes.Cut(body[6:], []byte{'\n'})
	if !ok || json.Unmarshal(header, &f) != nil || f.Prefix != p || f.Count < 1 || len(cells)%stride != 0 || len(cells)/stride < f.Count+64 {
		return filter{}, nil, bad
	}
	return f, cells, nil
}

func load(dir string, p int) (filter, error) {
	b, err := os.ReadFile(file(dir, p))
	if err != nil {
		return filter{}, err
	}
	f, cells, err := decodeHeader(b, p)
	if err != nil {
		return filter{}, err
	}
	stride := f.Width / 8
	f.Cells = make([]uint32, len(cells)/stride)
	for i := range f.Cells {
		var raw [4]byte
		copy(raw[:], cells[i*stride:(i+1)*stride])
		f.Cells[i] = binary.LittleEndian.Uint32(raw[:])
	}
	return f, nil
}

// Single writer, atomic rename in the same directory.
func save(path string, b []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	_, err = out.Write(b)
	if err == nil {
		err = out.Sync()
	}
	if e := out.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	if err = os.Rename(tmp, path); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
