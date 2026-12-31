package computer

import (
	"encoding/binary"
	"errors"
	"strings"
)

var order = binary.NativeEndian

var errMalformed = errors.New("computer: malformed message from the compositor")

// message takes one whole event off buf. ok is false while it is incomplete.
func message(buf []byte) (object uint32, opcode uint16, body, rest []byte, ok bool, err error) {
	if len(buf) < 8 {
		return 0, 0, nil, buf, false, nil
	}
	word := order.Uint32(buf[4:])
	size := int(word >> 16)
	if size < 8 || size%4 != 0 {
		return 0, 0, nil, buf, false, errMalformed
	}
	if len(buf) < size {
		return 0, 0, nil, buf, false, nil
	}
	return order.Uint32(buf), uint16(word), buf[8:size], buf[size:], true, nil
}

// args reads event arguments. Reading past the end sets bad and yields zeros.
type args struct {
	b   []byte
	bad bool
}

func (a *args) u32() uint32 {
	if len(a.b) < 4 {
		a.bad, a.b = true, nil
		return 0
	}
	v := order.Uint32(a.b)
	a.b = a.b[4:]
	return v
}

func (a *args) i32() int { return int(int32(a.u32())) }

func (a *args) str() string {
	n := int(a.u32())
	padded := (n + 3) &^ 3
	if n < 0 || padded < 0 || padded > len(a.b) {
		a.bad, a.b = true, nil
		return ""
	}
	s := strings.TrimRight(string(a.b[:n]), "\x00")
	a.b = a.b[padded:]
	return s
}

// request encodes a call. Values are uint32, int (signed) or string.
func request(object uint32, opcode uint16, values ...any) []byte {
	b := make([]byte, 8, 32)
	for _, value := range values {
		switch v := value.(type) {
		case uint32:
			b = order.AppendUint32(b, v)
		case int:
			b = order.AppendUint32(b, uint32(int32(v)))
		case string:
			b = order.AppendUint32(b, uint32(len(v)+1))
			b = append(append(b, v...), make([]byte, 4-len(v)%4)...)
		}
	}
	order.PutUint32(b, object)
	order.PutUint32(b[4:], uint32(len(b))<<16|uint32(opcode))
	return b
}
