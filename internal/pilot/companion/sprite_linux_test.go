package companion

import (
	"bytes"
	"encoding/base64"
	"image/color"
	"image/png"
	"maps"
	"strings"
	"testing"

	"github.com/homelab-0/agent-flow-kit/internal/tui"
)

func TestFramesCoverThePanelsPoses(t *testing.T) {
	got, err := frames()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 36 || got["wide"].BangX < 0 || got["sleep3"].Z != 3 || got["walk4"].Src == got["walk12"].Src {
		t.Fatalf("%d frames", len(got))
	}
	for name, f := range got {
		if !strings.HasPrefix(f.Src, "data:image/png;base64,") {
			t.Error(name)
		}
	}
}

func TestFramesAreStablePictures(t *testing.T) {
	got, err := frames()
	if err != nil {
		t.Fatal(err)
	}
	again, err := frames()
	if err != nil || !maps.Equal(got, again) {
		t.Fatalf("a second drawing differs: %v", err)
	}
	size := tui.EscFrame(tui.Pose{}).Rows
	for name, f := range got {
		raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(f.Src, "data:image/png;base64,"))
		if err != nil {
			t.Fatal(name, err)
		}
		cfg, err := png.DecodeConfig(bytes.NewReader(raw))
		if err != nil || cfg.Width != len(size[0]) || cfg.Height != len(size) {
			t.Errorf("%s: %dx%d, %v", name, cfg.Width, cfg.Height, err)
		}
		if name != "wide" && f.BangX != -1 {
			t.Errorf("%s has a bang at %d", name, f.BangX)
		}
	}
}

func TestDataURIPixels(t *testing.T) {
	px := tui.EscPixels{Rows: []string{"a.", ".b"}, Palette: map[string]string{"a": "#010203", "b": "#fffefd"}}
	src, err := dataURI(px)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(src, "data:image/png;base64,"))
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []color.NRGBA{{1, 2, 3, 255}, {}, {}, {255, 254, 253, 255}} {
		if got := color.NRGBAModel.Convert(img.At(i%2, i/2)); got != want {
			t.Errorf("pixel %d: %v, want %v", i, got, want)
		}
	}
	px.Palette["a"] = "#nothex"
	if _, err := dataURI(px); err == nil {
		t.Error("a bad color was accepted")
	}
}
