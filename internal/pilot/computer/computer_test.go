package computer

import (
	"bytes"
	"image/png"
	"testing"
)

func TestMessages(t *testing.T) {
	whole := request(7, 2, uint32(5), "wl_seat", -1)
	for n := range len(whole) {
		if _, _, _, rest, ok, err := message(whole[:n]); ok || err != nil || len(rest) != n {
			t.Fatalf("%d bytes: ok=%v err=%v", n, ok, err)
		}
	}
	object, op, body, rest, ok, err := message(append(whole, 9))
	a := &args{b: body}
	if !ok || err != nil || object != 7 || op != 2 || len(rest) != 1 || a.u32() != 5 || a.str() != "wl_seat" || a.i32() != -1 || a.bad {
		t.Fatal("a whole message did not decode")
	}
	for _, size := range []uint32{0, 4, 10} {
		bad := request(1, 0, uint32(0))
		order.PutUint32(bad[4:], size<<16)
		if _, _, _, _, ok, err := message(bad); ok || err == nil {
			t.Errorf("size %d accepted", size)
		}
	}
	for _, body := range [][]byte{nil, {1, 2}, order.AppendUint32(nil, 100), order.AppendUint32(nil, 0xffffffff)} {
		if a := (&args{b: body}); a.str() != "" || !a.bad {
			t.Errorf("string from %v accepted", body)
		}
	}
}

func TestPicture(t *testing.T) {
	// A 2x1 capture, red then blue, stored bottom-up with padding.
	s := shot{format: 1, width: 2, height: 1, stride: 12, flipped: true, pix: []byte{0, 0, 255, 0, 255, 0, 0, 0, 1, 1, 1, 1}}
	for transform, want := range [][2]int{{2, 1}, {1, 2}, {2, 1}, {1, 2}, {2, 1}, {1, 2}, {2, 1}, {1, 2}} {
		f, err := picture(s, transform)
		if err != nil || [2]int{f.Width, f.Height} != want {
			t.Fatalf("transform %d: %dx%d %v", transform, f.Width, f.Height, err)
		}
		img, err := png.Decode(bytes.NewReader(f.PNG))
		if err != nil {
			t.Fatal(err)
		}
		r, _, b, _ := img.At(0, 0).RGBA()
		if redFirst := transform == 0 || transform == 1 || transform == 5 || transform == 6; redFirst != (r > b) {
			t.Errorf("transform %d: red first is %v", transform, r > b)
		}
	}
	for _, turn := range []int{-1, 8, 9} {
		if _, err := picture(s, turn); err == nil {
			t.Errorf("accepted turn %d", turn)
		}
	}
	big := shot{format: 1, width: 3840, height: 2160, stride: 15360, pix: make([]byte, 15360*2160)}
	if f, err := picture(big, 0); err != nil || f.Width != 1600 || f.Height != 900 {
		t.Errorf("large picture became %dx%d, %v", f.Width, f.Height, err)
	}
	for _, bad := range []shot{{format: 99, width: 1, height: 1, stride: 4}, {format: 1, width: 2, height: 1, stride: 4}, {format: 1, width: 16000, height: 16000, stride: 64000}} {
		if bad.check() == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}
