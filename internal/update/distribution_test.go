package update

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestManualDistributionLeavesMagpieUpdatesAlone(t *testing.T) {
	wasManual := ManualDistribution()
	t.Cleanup(func() { manualDistribution.Store(wasManual) })
	UseManualDistribution()
	t.Setenv("MAGPIE_UPDATE_FEED", "https://updates.example.invalid/latest")
	t.Setenv("MAGPIE_NOTES_FEED", "https://updates.example.invalid/notes")

	// Even an explicitly configured upstream feed is unavailable in the
	// packaged Pigeon binary.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Latest(ctx); !errors.Is(err, ErrManualDistribution) {
		t.Fatalf("Latest returned %v", err)
	}
	if _, err := NotesBetween(ctx, "0.1.0", "0.2.0", ""); !errors.Is(err, ErrManualDistribution) {
		t.Fatalf("NotesBetween returned %v", err)
	}
	if Feed() != "" || NotesFeed() != "" || ReleasePage("0.2.0") != "" {
		t.Fatal("manual distribution exposed an upstream release URL")
	}

	apps := t.TempDir()
	magpieStage := filepath.Join(apps, ".magpie-update")
	if err := os.Mkdir(magpieStage, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(magpieStage, "app")
	if err := os.WriteFile(marker, []byte("Magpie stage"), 0o600); err != nil {
		t.Fatal(err)
	}
	release := &Release{Version: "0.2.0", Assets: map[string]Asset{AppAsset(): {}}}
	pigeon := filepath.Join(apps, "Pigeon.app")
	if _, err := Stage(ctx, release, pigeon); !errors.Is(err, ErrManualDistribution) {
		t.Fatalf("Stage returned %v", err)
	}
	if err := Install(marker, pigeon); !errors.Is(err, ErrManualDistribution) {
		t.Fatalf("Install returned %v", err)
	}
	if got, err := os.ReadFile(marker); err != nil || string(got) != "Magpie stage" {
		t.Fatalf("Magpie's update stage changed: %q, %v", got, err)
	}
}
