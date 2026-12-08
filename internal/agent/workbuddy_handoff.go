package agent

import (
	"bytes"
	"errors"
	"net/url"
	"os"
	"path/filepath"

	"github.com/yetone/magpie/internal/edit"
	"github.com/yetone/magpie/internal/filememo"
	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/steady"
)

type workbuddyWiring struct {
	owned, transferable bool
}

func (a *Agent) workbuddyMagpieWiring() (workbuddyWiring, error) {
	return filememo.ReadNow("workbuddy-magpie-"+a.ID, a.Path, func(raw []byte) (workbuddyWiring, error) {
		d, err := workbuddyParse(edit.TrimBOM(raw))
		return readWorkBuddyWiring(d, a.ID, gateway.TokenFor(a.ID)), err
	})
}

// Match a route on the model itself. An unrelated local model or a URL
// in WorkBuddy's own metadata has no bearing on gateway ownership.
func readWorkBuddyWiring(d workbuddyDoc, agent string, keys ...string) workbuddyWiring {
	known := buddyModelKeys(d, keys...)
	var owned, local, other bool
	for _, raw := range d.models {
		e, vendor := workbuddyMine(raw)
		if buddyPigeonModel(e, agent) {
			other = true
			continue
		}
		if !vendor && (e.APIKey == "" || !known[e.APIKey]) {
			continue
		}
		u, err := url.Parse(e.URL)
		legacy := err == nil && u.Port() == "3425"
		owned = owned || legacy
		if nested := embeddedAgentURL(e.URL); nested != nil && nested.Port() == "3425" {
			owned = true
			other = true
			continue
		}
		if legacy && e.ID != "" && u.Scheme == "http" && magpieLoopback(u.Hostname()) &&
			u.User == nil && u.EscapedPath() == "/v1/chat/completions" && u.RawQuery == "" && !u.ForceQuery && u.Fragment == "" {
			local = true
		} else {
			other = true
		}
	}
	return workbuddyWiring{owned: owned, transferable: local && !other}
}

func workbuddyHandoffDestination(base string) bool {
	u, err := url.Parse(base)
	return err == nil && u.Port() != "" && u.Port() != "3425"
}

// MagpieHandoff reports whether the Agents page can offer a backed-up
// switch from the old local Magpie route to an available Pigeon catalog.
func (a *Agent) MagpieHandoff() bool {
	return a.workbuddyHandoffReady() && len(sharedModels(a.ID)) > 0
}

func (a *Agent) workbuddyHandoffReady() bool {
	if !buddyDesktop(a.ID) || !workbuddyHandoffDestination(gateway.URL()) {
		return false
	}
	w, err := a.workbuddyMagpieWiring()
	if err != nil || !w.transferable {
		return false
	}
	st, err := os.Lstat(a.Path)
	return err == nil && st.Mode().IsRegular() && !edit.IsHardLink(a.Path)
}

// MagpieHandoffError is a handoff refusal that the GUI can localize.
type MagpieHandoffError struct{ Said string }

func (e *MagpieHandoffError) Error() string { return e.Said }

var (
	errWorkBuddyHandoffChanged = &MagpieHandoffError{Said: "The WorkBuddy configuration changed. Refresh the Agent page and try again."}
	errWorkBuddyHandoffUnsafe  = &MagpieHandoffError{Said: "Pigeon cannot switch this WorkBuddy configuration. Disconnect WorkBuddy in Magpie first."}
	errWorkBuddyModelConflict  = &MagpieHandoffError{Said: "A WorkBuddy custom model has the same ID as a Pigeon model. Rename the custom model before switching."}
)

// HandoffMagpie connects a confirmed WorkBuddy handoff. The old entries
// stay in the snapshot, and Disconnect takes out only Pigeon's entries.
func (a *Agent) HandoffMagpie() (Connection, error) {
	if !buddyDesktop(a.ID) {
		return Connection{}, errWorkBuddyHandoffUnsafe
	}
	c, err := a.handoffWorkBuddy()
	a.rewired(err)
	return c, err
}

func (a *Agent) handoffWorkBuddy() (Connection, error) {
	buddyWriteMu.Lock()
	defer buddyWriteMu.Unlock()
	base := gateway.URL()
	if !workbuddyHandoffDestination(base) {
		return Connection{}, errWorkBuddyHandoffUnsafe
	}
	st, err := os.Lstat(a.Path)
	if err != nil {
		return Connection{}, err
	}
	if !st.Mode().IsRegular() || edit.IsHardLink(a.Path) {
		return Connection{}, errWorkBuddyHandoffUnsafe
	}
	original, err := os.ReadFile(a.Path)
	if err != nil {
		return Connection{}, err
	}
	d, err := workbuddyParse(edit.TrimBOM(original))
	if err != nil {
		return Connection{}, err
	}
	w := readWorkBuddyWiring(d, a.ID, gateway.TokenFor(a.ID), agentKey(a.ID))
	if !w.transferable {
		if !w.owned && a.Wired() {
			return Connection{How: "kept"}, nil
		}
		return Connection{}, errWorkBuddyHandoffUnsafe
	}
	models := sharedModels(a.ID)
	if len(models) == 0 {
		if err := a.noModelLeft(); err != nil {
			return Connection{}, err
		}
		return Connection{}, &AllHiddenError{Agent: a.Name}
	}
	unchanged := func() error {
		now, err := os.Lstat(a.Path)
		if err != nil || !os.SameFile(st, now) || edit.IsHardLink(a.Path) {
			return errWorkBuddyHandoffChanged
		}
		b, err := os.ReadFile(a.Path)
		if err != nil || !bytes.Equal(b, original) || gateway.URL() != base {
			return errWorkBuddyHandoffChanged
		}
		return nil
	}
	if err := buddyWriteDoc(a.Path, a.ID, true, place{}, d, models, buddyWriteOptions{write: func(data []byte) error {
		if err := unchanged(); err != nil {
			return err
		}
		if err := backupWorkBuddyHandoff(a.Path, original); err != nil {
			return err
		}
		if err := unchanged(); err != nil {
			return err
		}
		return edit.WriteAtomic(a.Path, data)
	}}); err != nil {
		return Connection{}, err
	}
	record(a.ID, "provider", magpieID)
	forget(a.ID+disconnectedKey, a.ID+".connect.was")
	return Connection{How: "magpie", Field: "provider", Value: magpieID}, nil
}

func backupWorkBuddyHandoff(path string, original []byte) error {
	backup := path + beforePigeon
	f, err := os.OpenFile(backup, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		f, err = os.CreateTemp(filepath.Dir(backup), filepath.Base(backup)+"-*")
	}
	if err != nil {
		return err
	}
	if _, err = f.Write(original); err == nil {
		err = steady.Sync(f)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}
