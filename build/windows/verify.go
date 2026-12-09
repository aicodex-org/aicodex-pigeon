// Verify the icon and version data extracted from a Windows release EXE.
package main

import (
	"bytes"
	"embed"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

//go:embed icon-*.png
var artwork embed.FS

func main() {
	if len(os.Args) != 3 {
		fmt.Fprintln(os.Stderr, "usage: go run ./build/windows <extracted PE resources> <package version>")
		os.Exit(2)
	}
	if err := verify(os.Args[1], os.Args[2]); err != nil {
		fmt.Fprintln(os.Stderr, "Windows release resources:", err)
		os.Exit(1)
	}
}

func verify(dir, packageVersion string) error {
	var resources struct {
		Icons   map[string]map[string]string `json:"RT_GROUP_ICON"`
		Version map[string]map[string]struct {
			Info map[string]map[string]string `json:"info"`
		} `json:"RT_VERSION"`
	}
	data, err := os.ReadFile(filepath.Join(dir, "winres.json"))
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, &resources); err != nil {
		return err
	}
	// Explorer uses the first icon group. Wails loads numeric group 3.
	icon := resources.Icons["#3"]["0000"]
	if len(resources.Icons) != 1 || len(resources.Icons["#3"]) != 1 || icon == "" {
		return fmt.Errorf("expected one icon group with resource ID 3")
	}
	info := resources.Version["#1"]["0409"].Info["0409"]
	for _, field := range []struct{ name, want string }{
		{"CompanyName", "Leagsoft"},
		{"FileDescription", "联软信鸽"},
		{"OriginalFilename", "pigeon.exe"},
		{"FileVersion", packageVersion},
	} {
		if info[field.name] != field.want {
			return fmt.Errorf("%s is %q, want %q", field.name, info[field.name], field.want)
		}
	}
	ico, err := os.ReadFile(filepath.Join(dir, icon))
	if err != nil {
		return err
	}
	return verifyIcon(ico)
}

func verifyIcon(ico []byte) error {
	const headerSize, entrySize = 6, 16
	if len(ico) < headerSize || !bytes.Equal(ico[:4], []byte{0, 0, 1, 0}) {
		return fmt.Errorf("invalid icon header")
	}
	order := binary.LittleEndian
	count := int(order.Uint16(ico[4:6]))
	end := headerSize + count*entrySize
	assets, err := artwork.ReadDir(".")
	if err != nil {
		return err
	}
	if count != len(assets) || len(ico) < end {
		return fmt.Errorf("expected %d icon sizes in resource ID 3", len(assets))
	}
	seen := make(map[int]bool, count)
	for i := 0; i < count; i++ {
		entry := ico[headerSize+i*entrySize:][:entrySize]
		size := int(entry[0])
		if size == 0 {
			size = 256
		}
		if entry[0] != entry[1] || seen[size] {
			return fmt.Errorf("unexpected %dpx icon entry", size)
		}
		seen[size] = true
		length := uint64(order.Uint32(entry[8:12]))
		start := uint64(order.Uint32(entry[12:16]))
		if start < uint64(end) || start+length > uint64(len(ico)) {
			return fmt.Errorf("truncated %dpx icon", size)
		}
		want, err := artwork.ReadFile(fmt.Sprintf("icon-%d.png", size))
		if err != nil || !bytes.Equal(ico[start:start+length], want) {
			return fmt.Errorf("%dpx icon differs from Pigeon artwork", size)
		}
	}
	return nil
}
