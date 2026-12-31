package computer

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
)

const longEdge = 1600

// layouts gives bytes per pixel and the bit offsets of red, green and blue.
var layouts = map[uint32][4]int{
	0: {4, 16, 8, 0}, 1: {4, 16, 8, 0}, // ARGB8888, XRGB8888
	0x34324241: {4, 0, 8, 16}, 0x34324258: {4, 0, 8, 16}, // ABGR8888, XBGR8888
	0x30335241: {4, 22, 12, 2}, 0x30335258: {4, 22, 12, 2}, // ARGB2101010, XRGB2101010
	0x30334241: {4, 2, 12, 22}, 0x30334258: {4, 2, 12, 22}, // ABGR2101010, XBGR2101010
	0x34324752: {3, 16, 8, 0}, 0x34324742: {3, 0, 8, 16}, // RGB888, BGR888
}

type shot struct {
	format                uint32
	width, height, stride int
	flipped               bool // rows run bottom to top
	pix                   []byte
}

func (s shot) check() error {
	l, known := layouts[s.format]
	if !known {
		return fmt.Errorf("computer: unsupported pixel format %#x", s.format)
	}
	if s.width < 1 || s.height < 1 || s.width > 16384 || s.height > 16384 || s.stride < s.width*l[0] || s.stride > 1<<28/s.height {
		return fmt.Errorf("computer: impossible picture size %dx%d, stride %d", s.width, s.height, s.stride)
	}
	return nil
}

// picture turns a capture the way the monitor shows it (transform is the
// wl_output value), shrinks it to the long edge limit and encodes it.
func picture(s shot, transform int) (Frame, error) {
	if transform < 0 || transform > 7 {
		return Frame{}, fmt.Errorf("computer: the monitor reports an impossible turn %d", transform)
	}
	l := layouts[s.format]
	w, h := s.width, s.height
	if transform&1 != 0 {
		w, h = h, w
	}
	fw, fh := w, h
	if long := max(w, h); long > longEdge {
		fw, fh = max(1, w*longEdge/long), max(1, h*longEdge/long)
	}
	img := image.NewRGBA(image.Rect(0, 0, fw, fh))
	for y := range fh {
		for x := range fw {
			var sum [3]int
			n := 0
			for v := y * h / fh; v < (y+1)*h/fh; v++ {
				for u := x * w / fw; u < (x+1)*w/fw; u++ {
					bx, by := source(u, v, w, h, transform)
					if s.flipped {
						by = s.height - 1 - by
					}
					p := s.pix[by*s.stride+bx*l[0]:]
					c := uint32(p[0]) | uint32(p[1])<<8 | uint32(p[2])<<16
					if l[0] == 4 {
						c |= uint32(p[3]) << 24
					}
					for i := range sum {
						sum[i] += int(c >> l[i+1] & 0xff)
					}
					n++
				}
			}
			copy(img.Pix[img.PixOffset(x, y):], []byte{byte(sum[0] / n), byte(sum[1] / n), byte(sum[2] / n), 0xff})
		}
	}
	var out bytes.Buffer
	err := (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&out, img)
	return Frame{PNG: out.Bytes(), Width: fw, Height: fh}, err
}

// source finds the captured pixel shown at u,v of a w by h upright picture.
func source(u, v, w, h, transform int) (int, int) {
	switch transform {
	case 1:
		return v, w - 1 - u
	case 2:
		return w - 1 - u, h - 1 - v
	case 3:
		return h - 1 - v, u
	case 4:
		return w - 1 - u, v
	case 5:
		return v, u
	case 6:
		return u, h - 1 - v
	case 7:
		return h - 1 - v, w - 1 - u
	}
	return u, v
}
