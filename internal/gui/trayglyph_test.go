//go:build !nogui

package gui

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"slices"
	"testing"

	"github.com/godbus/dbus/v5"
)

// ylorn on Discord: a Linux bar's tray icon was the app's icon, a bird on
// an opaque white tile, which a bar tinting its icons by their alpha
// turned into a solid block. It is the bird's silhouette alone, in one
// colour on transparency, light unless the desktop prefers light; the Mac
// keeps its template and Windows the app's icon.
func TestTrayIconPerOS(t *testing.T) {
	for _, c := range []struct {
		light bool
		want  color.NRGBA
	}{{false, trayGlyphLight}, {true, trayGlyphDark}} {
		icon, template := trayIconFor("linux", c.light)
		if template {
			t.Errorf("linux: a template icon, which no Linux bar tints")
		}
		img, err := png.Decode(bytes.NewReader(icon))
		if err != nil {
			t.Fatal(err)
		}
		big, _ := trayLinux.ReadFile("traylinux/bird-64.png")
		glyph, _ := png.Decode(bytes.NewReader(big))
		if glyph == nil || img.Bounds() != glyph.Bounds() {
			t.Fatalf("linux: %v, want the largest Linux bird's", img.Bounds())
		}
		b := img.Bounds()
		shown := 0
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := b.Min.X; x < b.Max.X; x++ {
				p := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
				g := color.NRGBAModel.Convert(glyph.At(x, y)).(color.NRGBA)
				if p.A != g.A {
					t.Fatalf("linux light=%v: alpha %d at %d,%d, want the bird's %d (a tile or another shape)", c.light, p.A, x, y, g.A)
				}
				if p.A > 0 {
					shown++
					if p.R != c.want.R || p.G != c.want.G || p.B != c.want.B {
						t.Fatalf("linux light=%v: %v at %d,%d, want every pixel %v", c.light, p, x, y, c.want)
					}
				}
			}
		}
		if shown == 0 || shown == b.Dx()*b.Dy() {
			t.Fatalf("linux: %d of %d pixels shown, want the silhouette on transparency", shown, b.Dx()*b.Dy())
		}
	}
	if icon, template := trayIconFor("darwin", false); !template || !bytes.Equal(icon, trayIcon) {
		t.Errorf("darwin: want the template bird")
	}
	if icon, template := trayIconFor("windows", false); template || !bytes.Equal(icon, winTrayIcon) {
		t.Errorf("windows: want the Windows tile")
	}
	if img, _ := png.Decode(bytes.NewReader(trayGlyph(trayGlyphLight))); img == nil || img.ColorModel() != color.NRGBAModel {
		t.Errorf("trayGlyph: want an NRGBA png, got %T", img)
	}
}

// The wing and body of the monochrome Pigeon mark must read at the smallest
// Linux bar size and as a macOS template, with solid pixels and clear margins.
func TestTraySilhouetteLegible(t *testing.T) {
	birds := linuxTrayBirds(trayGlyphLight)
	var sizes []int
	for _, b := range birds {
		sizes = append(sizes, b.Bounds().Dx())
	}
	for _, want := range []int{16, 22, 24, 32, 44, 48} {
		if !slices.Contains(sizes, want) {
			t.Errorf("Linux tray birds %v: no %dpx, which a bar draws at", sizes, want)
		}
	}
	if !slices.IsSorted(sizes) {
		t.Errorf("Linux tray birds %v: want the smallest first", sizes)
	}
	mac, err := png.Decode(bytes.NewReader(trayIcon))
	if err != nil {
		t.Fatal(err)
	}
	imgs := map[string]image.Image{"tray.png": mac}
	for _, b := range birds {
		imgs[fmt.Sprintf("linux %dpx", b.Bounds().Dx())] = b
	}
	for name, img := range imgs {
		bounds := img.Bounds()
		var solid [2]int
		for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
			for x := bounds.Min.X; x < bounds.Max.X; x++ {
				_, _, _, alpha := img.At(x, y).RGBA()
				if alpha == 0 {
					continue
				}
				if x == bounds.Min.X || x == bounds.Max.X-1 || y == bounds.Min.Y || y == bounds.Max.Y-1 {
					t.Errorf("%s: mark touches the canvas edge at %d,%d", name, x, y)
				}
				if alpha >= 0xe600 {
					half := (x - bounds.Min.X) * 2 / bounds.Dx()
					solid[half]++
				}
			}
		}
		if min(solid[0], solid[1]) < bounds.Dx()*bounds.Dy()/12 {
			t.Errorf("%s: mark's solid pixels by half = %v", name, solid)
		}
	}
}

// The portal's color-scheme: 1 prefers dark, 2 light, 0 neither; Read
// wraps it in a second variant, ReadOne and SettingChanged don't.
func TestPortalLight(t *testing.T) {
	for _, c := range []struct {
		v    dbus.Variant
		want bool
	}{
		{dbus.MakeVariant(uint32(2)), true},
		{dbus.MakeVariant(dbus.MakeVariant(uint32(2))), true},
		{dbus.MakeVariant(uint32(1)), false},
		{dbus.MakeVariant(dbus.MakeVariant(uint32(0))), false},
		{dbus.MakeVariant("light"), false},
	} {
		if got := portalLight(c.v); got != c.want {
			t.Errorf("portalLight(%v) = %v, want %v", c.v, got, c.want)
		}
	}
}
