// Package gguf reads the header of a GGUF model file: its metadata and
// its tensor table, which say a model's shape and how big each part of
// it is. It reads from any stream, so a header can be read from the
// first few megabytes of a file on Hugging Face without the rest.
package gguf

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
)

// Limits keep a hostile or broken header from making the reader allocate
// or read without end.
const (
	maxKVs        = 1 << 16
	maxTensors    = 1 << 20
	maxString     = 16 << 20 // a chat template can be large; a key isn't
	maxKeptString = 1 << 20
	maxArray      = 1 << 26
	maxKeptArray  = 4096 // numeric arrays kept (per-layer values)
	maxKeptTotal  = 1 << 16
	maxDimProduct = 1 << 48
	maxDims       = 8
)

// Header is what a GGUF file says about itself.
type Header struct {
	Version uint32
	// Meta holds each metadata value: uint64, int64, float64, bool,
	// string, or for an array, []any of its first values (numbers and
	// short arrays only) or an ArrayInfo when AFK didn't keep it.
	Meta    map[string]any
	Tensors []Tensor
}

// ArrayInfo stands for an array that wasn't kept (a tokenizer's
// vocabulary, say): its element type and length.
type ArrayInfo struct {
	Type uint32
	Len  uint64
}

// Tensor is one entry of the tensor table.
type Tensor struct {
	Name string
	Dims []uint64
	Type uint32
}

// Elements is how many values the tensor holds; ok is false for
// dimensions no real tensor has (their product past 2^48).
func (t Tensor) Elements() (uint64, bool) {
	n := uint64(1)
	for _, d := range t.Dims {
		if d != 0 && n > maxDimProduct/d {
			return 0, false
		}
		n *= d
	}
	return n, true
}

// Bytes is the tensor's size in the file; ok is false for a type AFK
// doesn't know the size of.
func (t Tensor) Bytes() (uint64, bool) {
	s, ok := typeSizes[t.Type]
	n, sane := t.Elements()
	if !ok || !sane {
		return 0, false
	}
	return n / s.block * s.bytes, true
}

type typeSize struct{ block, bytes uint64 }

// typeSizes are ggml's tensor types: values per block and bytes per block.
var typeSizes = map[uint32]typeSize{
	0: {1, 4}, 1: {1, 2}, 2: {32, 18}, 3: {32, 20}, 6: {32, 22}, 7: {32, 24}, 8: {32, 34}, 9: {32, 36},
	10: {256, 84}, 11: {256, 110}, 12: {256, 144}, 13: {256, 176}, 14: {256, 210}, 15: {256, 292},
	16: {256, 66}, 17: {256, 74}, 18: {256, 98}, 19: {256, 50}, 20: {32, 18}, 21: {256, 110},
	22: {256, 82}, 23: {256, 136}, 24: {1, 1}, 25: {1, 2}, 26: {1, 4}, 27: {1, 8}, 28: {1, 8},
	29: {256, 56}, 30: {1, 2}, 34: {256, 54}, 35: {256, 66}, 39: {32, 17},
}

// ErrShort means the stream ended inside the header: the caller read too
// little of the file.
var ErrShort = errors.New("the header goes on past what was read")

// Read reads a header from r. With tensors false it stops after the
// metadata.
func Read(r io.Reader, tensors bool) (*Header, error) {
	br := &reader{r: bufio.NewReaderSize(r, 64<<10)}
	magic := br.bytes(4)
	if br.err == nil && string(magic) != "GGUF" {
		return nil, errors.New("not a GGUF file")
	}
	h := &Header{Version: br.u32(), Meta: map[string]any{}}
	if br.err == nil && (h.Version < 2 || h.Version > 3) {
		return nil, fmt.Errorf("GGUF version %d, which AFK doesn't read", h.Version)
	}
	nt, nkv := br.u64(), br.u64()
	if br.err == nil && (nkv > maxKVs || nt > maxTensors) {
		return nil, fmt.Errorf("a header with %d tensors and %d values isn't one AFK reads", nt, nkv)
	}
	for i := uint64(0); i < nkv && br.err == nil; i++ {
		k := br.str(1024)
		t := br.u32()
		v := br.value(t, 0)
		if br.err == nil {
			h.Meta[k] = v
		}
	}
	if tensors {
		for i := uint64(0); i < nt && br.err == nil; i++ {
			name := br.str(4096)
			nd := br.u32()
			if br.err != nil {
				break // a failed read leaves nd meaningless
			}
			if nd > maxDims {
				br.err = fmt.Errorf("tensor %q has %d dimensions", Clean(name, 80), nd)
				break
			}
			t := Tensor{Name: name}
			for d := uint32(0); d < nd; d++ {
				t.Dims = append(t.Dims, br.u64())
			}
			t.Type = br.u32()
			br.u64() // offset
			if br.err == nil {
				h.Tensors = append(h.Tensors, t)
			}
		}
	}
	if br.err != nil {
		if errors.Is(br.err, io.EOF) || errors.Is(br.err, io.ErrUnexpectedEOF) {
			return nil, ErrShort
		}
		return nil, br.err
	}
	return h, nil
}

type reader struct {
	r   *bufio.Reader
	err error
	buf [8]byte
	// kept is how many array values have been kept, against
	// maxKeptTotal: a header of many small arrays can't grow without end.
	kept int
}

func (b *reader) bytes(n int) []byte {
	if b.err != nil {
		return nil
	}
	p := make([]byte, n)
	_, b.err = io.ReadFull(b.r, p)
	return p
}

func (b *reader) fixed(n int) []byte {
	if b.err != nil {
		return b.buf[:n]
	}
	_, b.err = io.ReadFull(b.r, b.buf[:n])
	return b.buf[:n]
}

func (b *reader) skip(n uint64) {
	if b.err != nil {
		return
	}
	for n > 0 {
		k := n
		if k > 1<<30 {
			k = 1 << 30
		}
		d, err := b.r.Discard(int(k))
		n -= uint64(d)
		if err != nil {
			b.err = err
			return
		}
	}
}

func (b *reader) u32() uint32 { return binary.LittleEndian.Uint32(b.fixed(4)) }
func (b *reader) u64() uint64 { return binary.LittleEndian.Uint64(b.fixed(8)) }

// str reads a string; one longer than keep is skipped and read as "".
func (b *reader) str(keep uint64) string {
	n := b.u64()
	if b.err != nil {
		return ""
	}
	if n > maxString {
		b.err = fmt.Errorf("a string of %d bytes in the header", n)
		return ""
	}
	if n > keep {
		b.skip(n)
		return ""
	}
	return string(b.bytes(int(n)))
}

var scalarSize = map[uint32]uint64{0: 1, 1: 1, 2: 2, 3: 2, 4: 4, 5: 4, 6: 4, 7: 1, 10: 8, 11: 8, 12: 8}

func (b *reader) value(t uint32, depth int) any {
	switch t {
	case 0:
		return uint64(b.fixed(1)[0])
	case 1:
		return int64(int8(b.fixed(1)[0]))
	case 2:
		return uint64(binary.LittleEndian.Uint16(b.fixed(2)))
	case 3:
		return int64(int16(binary.LittleEndian.Uint16(b.fixed(2))))
	case 4:
		return uint64(b.u32())
	case 5:
		return int64(int32(b.u32()))
	case 6:
		return float64(math.Float32frombits(b.u32()))
	case 7:
		return b.fixed(1)[0] != 0
	case 8:
		return b.str(maxKeptString)
	case 10:
		return b.u64()
	case 11:
		return int64(b.u64())
	case 12:
		return math.Float64frombits(b.u64())
	case 9:
		et, n := b.u32(), b.u64()
		if b.err != nil {
			return nil
		}
		if n > maxArray || depth > 2 {
			b.err = fmt.Errorf("an array of %d values in the header", n)
			return nil
		}
		if sz, ok := scalarSize[et]; ok && (n > maxKeptArray || et == 7 || b.kept+int(n) > maxKeptTotal) {
			b.skip(sz * n)
			return ArrayInfo{Type: et, Len: n}
		}
		if et == 8 {
			for i := uint64(0); i < n && b.err == nil; i++ {
				l := b.u64()
				if b.err == nil && l > maxString {
					b.err = fmt.Errorf("a string of %d bytes in the header", l)
				}
				b.skip(l)
			}
			return ArrayInfo{Type: et, Len: n}
		}
		if _, ok := scalarSize[et]; !ok {
			// strings or arrays: read past them, keep nothing
			for i := uint64(0); i < n && b.err == nil; i++ {
				b.value(et, depth+1)
			}
			return ArrayInfo{Type: et, Len: n}
		}
		b.kept += int(n)
		out := make([]any, 0, n)
		for i := uint64(0); i < n && b.err == nil; i++ {
			out = append(out, b.value(et, depth+1))
		}
		return out
	}
	if b.err == nil {
		b.err = fmt.Errorf("a value of unknown type %d in the header", t)
	}
	return nil
}

// Arch is the model's architecture (general.architecture).
func (h *Header) Arch() string { s, _ := h.Meta["general.architecture"].(string); return s }

// String is a string value, as the file has it: it may hold any byte.
func (h *Header) String(key string) string { s, _ := h.Meta[key].(string); return s }

// Clean keeps printable text only, cut to n bytes: what a file says goes
// to a terminal.
func Clean(s string, n int) string {
	s = strings.ToValidUTF8(s, "")
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f || (r >= 0x80 && r < 0xa0) || r == 0x2028 || r == 0x2029 || (r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) {
			return -1
		}
		return r
	}, s)
	if len(s) > n {
		s = strings.ToValidUTF8(s[:n], "")
	}
	return s
}

// Uint is a whole-number value, ok false when there is none.
func (h *Header) Uint(key string) (uint64, bool) { return asUint(h.Meta[key]) }

// ArchUint is "<arch>.<key>" as a whole number.
func (h *Header) ArchUint(key string) (uint64, bool) { return h.Uint(h.Arch() + "." + key) }

// PerLayer is "<arch>.<key>" for each of n layers: one value for all, or
// the array the file gives per layer. ok is false when it is missing or
// its array has another length.
func (h *Header) PerLayer(key string, n int) ([]uint64, bool) {
	if n <= 0 || n > maxKeptArray {
		return nil, false
	}
	v := h.Meta[h.Arch()+"."+key]
	if u, ok := asUint(v); ok {
		out := make([]uint64, n)
		for i := range out {
			out[i] = u
		}
		return out, true
	}
	a, ok := v.([]any)
	if !ok || len(a) != n {
		return nil, false
	}
	out := make([]uint64, n)
	for i, x := range a {
		u, ok := asUint(x)
		if !ok {
			return nil, false
		}
		out[i] = u
	}
	return out, true
}

func asUint(v any) (uint64, bool) {
	switch x := v.(type) {
	case uint64:
		return x, true
	case int64:
		if x >= 0 {
			return uint64(x), true
		}
	case float64:
		if x >= 0 && x == math.Trunc(x) && x < 1<<63 {
			return uint64(x), true
		}
	}
	return 0, false
}

// IsExpert says a tensor holds a mixture-of-experts layer's experts
// (llama.cpp's "ffn_*_exps"), which llama.cpp can keep in system memory.
func IsExpert(name string) bool { return strings.Contains(name, "_exps") }
