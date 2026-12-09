//go:build ignore

// Run from the repository root with make icons. Pigeon.png is the original
// artwork. The monochrome menu-bar marks are traced from its light pixels.
package main

import (
	"bytes"
	_ "embed"
	"encoding/binary"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"

	"golang.org/x/image/draw"
)

//go:embed pigeon.png
var artwork []byte

func main() {
	if err := generate(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func generate() error {
	master, err := png.Decode(bytes.NewReader(artwork))
	if err != nil {
		return err
	}
	full := master.Bounds()
	tile := full.Inset(full.Dx() / 14)
	app := func(size int) *image.NRGBA { return scaled(master, full, size) }
	windows := func(size int) image.Image {
		img := scaled(master, tile, size)
		// Keep the visible edge antialiased while making the tile itself opaque.
		for i := 3; i < len(img.Pix); i += 4 {
			if img.Pix[i] >= 250 {
				img.Pix[i] = 255
			}
		}
		return img
	}
	glyph, bounds := silhouette(master)
	if bounds.Empty() {
		return fmt.Errorf("no pigeon silhouette in the source icon")
	}

	for _, item := range []struct {
		name string
		size int
	}{
		{"internal/gui/icon-1024.png", 1024},
		{"internal/gui/icon-256.png", 256},
		{"internal/gui/assets/icons/pigeon-favicon.png", 64},
		{"internal/gui/assets/icons/apple-touch-icon.png", 180},
		{"internal/gui/assets/icons/icon-512.png", 512},
		{"internal/desktopiso/pigeon.png", 128},
	} {
		if err := writePNG(item.name, app(item.size)); err != nil {
			return err
		}
	}
	for _, size := range []int{16, 32, 48, 128} {
		if err := writePNG(fmt.Sprintf("internal/browserext/ext/icon-%d.png", size), windows(size)); err != nil {
			return err
		}
	}
	for _, size := range []int{16, 20, 24, 32, 40, 48, 64, 128, 256} {
		if err := writePNG(fmt.Sprintf("build/windows/icon-%d.png", size), windows(size)); err != nil {
			return err
		}
	}
	if err := writeICO("internal/gui/icon-windows.ico", windows, []int{16, 20, 24, 32, 40, 48, 64}); err != nil {
		return err
	}

	if err := writePNG("internal/gui/tray.png", tray(glyph, bounds, 44, 34, 0)); err != nil {
		return err
	}
	for frame := 1; frame < 30; frame++ {
		position := float64(frame) / 30
		lift := int(math.Round(3 * math.Sin(math.Pi*position) * math.Pow(math.Sin(3*math.Pi*position), 2)))
		picture := tray(glyph, bounds, 44, 34, lift)
		if err := writePNG(fmt.Sprintf("internal/gui/trayflap/flap-%02d.png", frame), picture); err != nil {
			return err
		}
	}
	for _, size := range []int{16, 20, 22, 24, 32, 40, 44, 48, 64} {
		picture := tray(glyph, bounds, size, size*9/10, 0)
		if err := writePNG(fmt.Sprintf("internal/gui/traylinux/bird-%d.png", size), picture); err != nil {
			return err
		}
	}
	return writeICNS("build/darwin/pigeon.icns", app)
}

func scaled(src image.Image, from image.Rectangle, size int) *image.NRGBA {
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, from, draw.Src, nil)
	return dst
}

// The white pigeon and its mint wing are much lighter than the indigo tile.
// Use the green channel for both, keeping the antialiased outline and eye.
func silhouette(src image.Image) (*image.NRGBA, image.Rectangle) {
	glyph := image.NewNRGBA(src.Bounds())
	var bounds image.Rectangle
	area := src.Bounds().Inset(src.Bounds().Dx() / 6)
	for y := area.Min.Y; y < area.Max.Y; y++ {
		for x := area.Min.X; x < area.Max.X; x++ {
			_, green, _, _ := src.At(x, y).RGBA()
			alpha := min(255, max(0, (int(green>>8)-80)*255/125))
			if alpha != 0 {
				glyph.SetNRGBA(x, y, color.NRGBA{A: byte(alpha)})
				bounds = bounds.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	return glyph, bounds
}

func tray(glyph image.Image, from image.Rectangle, size, width, lift int) image.Image {
	height := (from.Dy()*width + from.Dx()/2) / from.Dx()
	origin := image.Pt((size-width)/2, (size-height)/2-lift)
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	draw.CatmullRom.Scale(dst, image.Rectangle{Min: origin, Max: origin.Add(image.Pt(width, height))}, glyph, from, draw.Src, nil)
	return dst
}

func writePNG(path string, img image.Image) error {
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := png.Encode(file, img); err != nil {
		file.Close()
		return err
	}
	return file.Close()
}

func writeICO(path string, icon func(int) image.Image, sizes []int) error {
	le := binary.LittleEndian
	header := le.AppendUint16([]byte{0, 0, 1, 0}, uint16(len(sizes)))
	offset := 6 + 16*len(sizes)
	var images bytes.Buffer
	for _, size := range sizes {
		var data bytes.Buffer
		if err := png.Encode(&data, icon(size)); err != nil {
			return err
		}
		header = append(header, byte(size), byte(size), 0, 0, 1, 0, 32, 0)
		header = le.AppendUint32(header, uint32(data.Len()))
		header = le.AppendUint32(header, uint32(offset))
		offset += data.Len()
		images.Write(data.Bytes())
	}
	return os.WriteFile(path, append(header, images.Bytes()...), 0o644)
}

// Finder expects ARGB for the 16px and 32px 1x images. Retina and larger
// images use PNG. Record lengths include the eight-byte header.
func writeICNS(path string, icon func(int) *image.NRGBA) error {
	var records []byte
	records = appendICNSRecord(records, "ic04", finderARGB(icon(16)))
	records = appendICNSRecord(records, "ic05", finderARGB(icon(32)))
	for _, entry := range []struct {
		kind string
		size int
	}{
		{"ic07", 128}, {"ic08", 256}, {"ic09", 512},
		{"ic11", 32}, {"ic12", 64}, {"ic13", 256}, {"ic14", 512}, {"ic10", 1024},
	} {
		var data bytes.Buffer
		if err := png.Encode(&data, icon(entry.size)); err != nil {
			return err
		}
		records = appendICNSRecord(records, entry.kind, data.Bytes())
	}
	header := binary.BigEndian.AppendUint32([]byte("icns"), uint32(len(records)+8))
	return os.WriteFile(path, append(header, records...), 0o644)
}

func appendICNSRecord(records []byte, kind string, payload []byte) []byte {
	records = append(records, kind...)
	records = binary.BigEndian.AppendUint32(records, uint32(len(payload)+8))
	return append(records, payload...)
}

func finderARGB(img *image.NRGBA) []byte {
	bounds := img.Bounds()
	payload := []byte("ARGB")
	plane := make([]byte, bounds.Dx()*bounds.Dy())
	for _, channel := range []int{3, 0, 1, 2} {
		offset := 0
		for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
			for x := bounds.Min.X; x < bounds.Max.X; x++ {
				plane[offset] = img.Pix[img.PixOffset(x, y)+channel]
				offset++
			}
		}
		// Use literal packets of up to 128 pixels for each color plane.
		for start := 0; start < len(plane); start += 128 {
			end := min(start+128, len(plane))
			payload = append(payload, byte(end-start-1))
			payload = append(payload, plane[start:end]...)
		}
	}
	return payload
}
