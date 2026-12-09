package darwin

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/image/draw"
)

func TestPigeonFinderIconSmallSizes(t *testing.T) {
	icon, err := os.ReadFile("pigeon.icns")
	if err != nil {
		t.Fatal(err)
	}
	if len(icon) < 8 || string(icon[:4]) != "icns" || int(binary.BigEndian.Uint32(icon[4:8])) != len(icon) {
		t.Fatal("invalid ICNS header")
	}
	artwork, err := os.Open(filepath.Join("..", "icon", "pigeon.png"))
	if err != nil {
		t.Fatal(err)
	}
	defer artwork.Close()
	master, err := png.Decode(artwork)
	if err != nil {
		t.Fatal(err)
	}
	small := map[string]int{"ic04": 16, "ic05": 32}
	seen := make(map[string]bool)
	for records := icon[8:]; len(records) > 0; {
		if len(records) < 8 {
			t.Fatal("truncated ICNS record header")
		}
		kind := string(records[:4])
		size := int(binary.BigEndian.Uint32(records[4:8]))
		if size < 8 || size > len(records) {
			t.Fatalf("invalid ICNS record length for %s: %d", kind, size)
		}
		if kind == "icp4" || kind == "icp5" || kind == "icp6" {
			t.Errorf("%s uses a small-icon slot that Finder renders incorrectly", kind)
		}
		if seen[kind] {
			t.Errorf("duplicate ICNS record %s", kind)
		}
		seen[kind] = true
		if side, ok := small[kind]; ok {
			want := image.NewNRGBA(image.Rect(0, 0, side, side))
			draw.CatmullRom.Scale(want, want.Bounds(), master, master.Bounds(), draw.Src, nil)
			checkFinderARGB(t, kind, records[8:size], want)
		}
		records = records[size:]
	}
	for kind, side := range small {
		if !seen[kind] {
			t.Errorf("missing %s (%d×%d ARGB)", kind, side, side)
		}
	}
}

func checkFinderARGB(t *testing.T, kind string, payload []byte, want *image.NRGBA) {
	t.Helper()
	data, ok := bytes.CutPrefix(payload, []byte("ARGB"))
	if !ok {
		t.Fatalf("%s lacks the ARGB marker", kind)
	}
	pixels := want.Bounds().Dx() * want.Bounds().Dy()
	for _, channel := range []int{3, 0, 1, 2} {
		for offset := 0; offset < pixels; {
			if len(data) == 0 {
				t.Fatalf("%s has a truncated color plane", kind)
			}
			control := int(data[0])
			data = data[1:]
			n, width := control+1, control+1
			if control >= 128 {
				n, width = control-125, 1
			}
			if width > len(data) || n > pixels-offset {
				t.Fatalf("%s has an invalid color-plane packet", kind)
			}
			for i := range n {
				// Run packets use one sample. Literal packets have one per pixel.
				got := data[min(i, width-1)]
				sample := want.Pix[4*(offset+i)+channel]
				if got != sample {
					t.Fatalf("%s pixel %d, channel %d: got %d, want %d from the Pigeon artwork", kind, offset+i, channel, got, sample)
				}
			}
			data = data[width:]
			offset += n
		}
	}
	if len(data) != 0 {
		t.Errorf("%s has %d extra ARGB bytes", kind, len(data))
	}
}
