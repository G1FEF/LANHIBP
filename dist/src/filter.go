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
func (f filter) has(k key) bool { i, m, v := f.equation(k); return f.xor(i, m) == v }

func build(keys []key, tag string) (filter, error) {
	if len(keys) == 0 {
		return filter{}, errors.New("empty prefix")
	}
	f := filter{Prefix: keys[0].prefix(), Tag: tag, Count: len(keys)}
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
	b := append([]byte("R32v1 "), h...)
	b = append(b, '\n')
	for _, v := range cells {
		b = binary.LittleEndian.AppendUint32(b, v)
	}
	sum := sha256.Sum256(b)
	return append(b, sum[:]...)
}
func load(dir string, p int) (filter, error) {
	var f filter
	b, err := os.ReadFile(file(dir, p))
	if err != nil {
		return f, err
	}
	bad := errors.New("invalid filter")
	if len(b) < 32 || !bytes.HasPrefix(b, []byte("R32v1 ")) {
		return f, bad
	}
	body := b[:len(b)-32]
	sum := sha256.Sum256(body)
	if !bytes.Equal(sum[:], b[len(body):]) {
		return f, bad
	}
	header, cells, ok := bytes.Cut(body[6:], []byte{'\n'})
	if !ok || json.Unmarshal(header, &f) != nil || f.Prefix != p || f.Count < 1 || len(cells)%4 != 0 || len(cells) < 256 {
		return filter{}, bad
	}
	f.Cells = make([]uint32, len(cells)/4)
	for i := range f.Cells {
		f.Cells[i] = binary.LittleEndian.Uint32(cells[4*i:])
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
