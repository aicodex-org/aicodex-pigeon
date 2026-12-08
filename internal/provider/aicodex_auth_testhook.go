package provider

import (
	"net/http"
	"sync"
)

// aicodexMemoryStore is used by integration fixtures. The auth manager
// serializes its reads and writes just as it does platform stores.
type aicodexMemoryStore struct {
	mu         sync.Mutex
	credential *aicodexCredential
}

func (s *aicodexMemoryStore) load() (*aicodexCredential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.credential, nil
}
func (s *aicodexMemoryStore) save(c *aicodexCredential) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.credential = c
	return nil
}
func (s *aicodexMemoryStore) remove() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.credential = nil
	return nil
}

// AICodexAuthForTest sets an isolated credential store and HTTP client during
// a fixture's lifetime. Install it before starting the GUI or gateway.
func AICodexAuthForTest(client *http.Client) (restore func()) {
	previous := aicodexAuth
	aicodexAuth = newAICodexAuthManager(&aicodexMemoryStore{}, client, AICodexCredentialChanged)
	return func() {
		_ = aicodexAuth.signOut()
		aicodexAuth = previous
	}
}
