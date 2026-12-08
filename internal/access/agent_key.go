package access

import (
	"crypto/subtle"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/yetone/magpie/internal/filelock"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

const agentKeyPrefix = "sk-magpie-agent-"

func agentKeysPath() string { return filepath.Join(settings.Dir(), "agent-keys.json") }

// Enrollment also guards against concurrent changes from other Pigeon
// processes. Gateway authentication reads the atomically replaced file.
func lockAgentEnrollment() (func(), error) {
	unlock, held := filelock.Lock(agentKeysPath()+".lock", filelock.Wait)
	if !held {
		return nil, errors.New("Cannot lock the local Agent gateway keys")
	}
	return unlock, nil
}

// AgentKeySecret distinguishes these credentials even after revocation, so
// they never fall through to unauthenticated loopback behavior.
func AgentKeySecret(secret string) bool { return strings.HasPrefix(secret, agentKeyPrefix) }

func agentKeyName(agent string) string {
	switch agent {
	case "claude":
		return "Claude Code"
	case "cc-haha":
		return "cc-haha"
	case "codex":
		return "Codex"
	case "deveco":
		return "DevEco Code"
	case "workbuddy":
		return "WorkBuddy"
	case "workbuddy-ai":
		return "WorkBuddy AI"
	}
	return ""
}

func exactAgentRef(ref string) bool {
	return provider.IsAICodexGatewayRef(ref) && !strings.ContainsAny(ref, "*?[]\\") &&
		strings.IndexFunc(ref, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) < 0
}

func validAgentKey(key Key) bool {
	return key.ID != "" && !key.Off && agentKeyName(key.Agent) != "" && AgentKeySecret(key.Secret) &&
		len(key.Models) > 0 && !slices.ContainsFunc(key.Models, func(ref string) bool { return !exactAgentRef(ref) })
}

// AgentKey returns the current credential and granted models for an Agent
// config writer. A missing enrollment returns an empty Key.
func AgentKey(agent string) (Key, error) {
	keys, err := loadKeys(agentKeysPath())
	if err != nil {
		return Key{}, err
	}
	i := slices.IndexFunc(keys, func(k Key) bool { return k.Agent == agent })
	if i < 0 {
		return Key{}, nil
	}
	if !validAgentKey(keys[i]) {
		return Key{}, errors.New("Invalid locally managed Agent gateway key")
	}
	return keys[i], nil
}

// CheckAgentKey is for the gateway's local Agent route authenticator.
// The separate store keeps these keys out of general key management, export
// and authentication. The returned identity has only the model grants.
func CheckAgentKey(secret string) (owner string, who Identity, err error) {
	if !AgentKeySecret(secret) {
		return "", Identity{}, errUnknown
	}
	keys, err := loadKeys(agentKeysPath())
	if err != nil {
		return "", Identity{}, errUnknown
	}
	for _, key := range keys {
		if subtle.ConstantTimeCompare([]byte(secret), []byte(key.Secret)) == 1 && validAgentKey(key) {
			return key.Agent, Identity{KeyID: key.ID, KeyName: key.Name, Models: key.Models, MCP: []string{NoMCP}}, nil
		}
	}
	return "", Identity{}, errUnknown
}

// EnsureAgentKey persists an explicitly selected model scope and lets the
// config writer install its local credential. A changed grant gets a fresh
// secret, so an existing config cannot use new permissions before the write.
// The writer must publish its config atomically. On error, the old grant is
// restored without holding a lock required by gateway authentication.
func EnsureAgentKey(agent string, refs []string, write func(secret string) error) error {
	name := agentKeyName(agent)
	if name == "" || len(refs) == 0 || slices.ContainsFunc(refs, func(ref string) bool { return !exactAgentRef(ref) }) {
		return errors.New("Choose an exact AICodex Gateway model for this Agent")
	}
	models := slices.Clone(refs)
	slices.Sort(models)
	models = slices.Compact(models)
	unlock, err := lockAgentEnrollment()
	if err != nil {
		return err
	}
	defer unlock()
	key, before, err := installAgentKey(agent, name, models)
	if err != nil {
		return err
	}
	if err := write(key.Secret); err != nil {
		if key.Secret != before.Secret {
			if undoErr := restoreAgentKey(key, before); undoErr != nil {
				return errors.Join(err, fmt.Errorf("restore the previous Agent gateway key: %w", undoErr))
			}
		}
		return err
	}
	return nil
}

func installAgentKey(agent, name string, models []string) (key, before Key, err error) {
	keys, err := loadKeys(agentKeysPath())
	if err != nil {
		return Key{}, Key{}, err
	}
	i := slices.IndexFunc(keys, func(k Key) bool { return k.Agent == agent })
	if i >= 0 {
		before = keys[i]
		if !validAgentKey(before) {
			return Key{}, Key{}, errors.New("Invalid locally managed Agent gateway key")
		}
		if slices.Equal(before.Models, models) {
			return before, before, nil
		}
	}
	id := before.ID
	if id == "" {
		id, err = random(12)
		if err != nil {
			return Key{}, Key{}, err
		}
	}
	token, err := random(24)
	if err != nil {
		return Key{}, Key{}, err
	}
	key = Key{ID: id, Agent: agent, Name: name, Secret: agentKeyPrefix + token, Models: models}
	if i < 0 {
		keys = append(keys, key)
	} else {
		keys[i] = key
	}
	return key, before, saveKeys(agentKeysPath(), keys)
}

func restoreAgentKey(key, before Key) error {
	keys, err := loadKeys(agentKeysPath())
	if err != nil {
		return err
	}
	i := slices.IndexFunc(keys, func(k Key) bool { return k.Agent == key.Agent && k.Secret == key.Secret })
	if i < 0 {
		return nil
	}
	if before.ID == "" {
		keys = slices.Delete(keys, i, i+1)
	} else {
		keys[i] = before
	}
	return saveKeys(agentKeysPath(), keys)
}

// DeleteAgentKey revokes the Agent credential when the user disconnects it.
func DeleteAgentKey(agent string) error {
	unlock, err := lockAgentEnrollment()
	if err != nil {
		return err
	}
	defer unlock()
	keys, err := loadKeys(agentKeysPath())
	if err != nil {
		return err
	}
	remaining := slices.DeleteFunc(keys, func(k Key) bool { return k.Agent == agent })
	if len(remaining) == len(keys) {
		return nil
	}
	return saveKeys(agentKeysPath(), remaining)
}
