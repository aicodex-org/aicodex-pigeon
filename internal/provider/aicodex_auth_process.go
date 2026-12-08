package provider

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yetone/magpie/internal/filelock"
	"github.com/yetone/magpie/internal/settings"
)

// The desktop, tray and CLI can briefly overlap while serving the same
// profile. The lock protects token rotation across those processes, and an
// opaque revision keeps a cached credential from surviving external logout
// or replacement. Neither the lock nor the revision contains any secret.
type aicodexAuthProcess struct{ dir func() string }

func (p *aicodexAuthProcess) lock() (func(), error) {
	if p == nil {
		return func() {}, nil
	}
	release, held := filelock.Lock(filepath.Join(p.dir(), "aicodex-gateway.auth.lock"), 3*time.Second)
	if !held {
		return nil, errors.New("the AICodex gateway session is busy or cannot be locked")
	}
	return release, nil
}

func (p *aicodexAuthProcess) revisionPath() string {
	return filepath.Join(p.dir(), "aicodex-gateway.auth.revision")
}

func (p *aicodexAuthProcess) revision() (string, error) {
	if p == nil {
		return "", nil
	}
	b, err := os.ReadFile(p.revisionPath())
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil || len(b) > 64 {
		return "", errors.New("could not read the AICodex gateway session revision")
	}
	return string(b), nil
}

func (p *aicodexAuthProcess) change(revision string) error {
	if p == nil {
		return nil
	}
	if err := writePrivateQuiet(p.revisionPath(), []byte(revision)); err != nil {
		return errors.New("could not update the AICodex gateway session revision")
	}
	return nil
}

const (
	aicodexCleanRevision  = "out.clean."
	aicodexPendingRemoval = "out.pending."
)

func aicodexHasCredential(revision string) bool {
	return revision != "" && !strings.HasPrefix(revision, "out.")
}

func systemAICodexAuthManager() *aicodexAuthManager {
	a := newAICodexAuthManager(aicodexSystemCredentialStore{}, nil, AICodexCredentialChanged)
	a.process = &aicodexAuthProcess{dir: settings.Dir}
	a.configured = func(server string) bool {
		profile, err := activeAICodexProfile()
		return err == nil && profile.AICodexServer == server
	}
	return a
}

// latestForRefresh is called with the process lock. It checks the revision
// and rereads the current rotation (the last process may already have renewed
// it). A replacement session must never be mutated by this refresh.
func (a *aicodexAuthManager) latestForRefresh(previous *aicodexCredential, pending *aicodexRefresh) (*aicodexCredential, error) {
	if a.process == nil {
		return previous, nil
	}
	revision, err := a.process.revision()
	if err != nil {
		return nil, err
	}
	if revision != previous.Generation {
		return nil, ErrAICodexLoginRequired
	}
	latest, err := a.store.load()
	if err != nil {
		return nil, err
	}
	if latest == nil || latest.Generation != revision || latest.Server != previous.Server {
		return nil, ErrAICodexLoginRequired
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.refresh != pending || a.credential != previous {
		return nil, ErrAICodexLoginRequired
	}
	a.credential = latest
	return latest, nil
}
