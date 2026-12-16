package relay

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Device é o que o relay guarda de cada celular: só hashes, nunca a chave.
type Device struct {
	SecretHash string    `json:"secret_hash"`
	KeyHash    string    `json:"key_hash"`
	Created    time.Time `json:"created"`
	LastSeen   time.Time `json:"last_seen"`
	Version    string    `json:"version,omitempty"`
}

// Store persiste os aparelhos num arquivo JSON (gravação atômica).
type Store struct {
	path string
	mu   sync.RWMutex
	devs map[string]Device
}

func OpenStore(path string) (*Store, error) {
	s := &Store{path: path, devs: map[string]Device{}}
	if path == "" {
		return s, nil
	}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &s.devs); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Store) Get(id string) (Device, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	d, ok := s.devs[id]
	return d, ok
}

func (s *Store) Put(id string, d Device) error {
	s.mu.Lock()
	s.devs[id] = d
	snapshot, err := json.MarshalIndent(s.devs, "", " ")
	s.mu.Unlock()
	if err != nil || s.path == "" {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(tmp, snapshot, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

func (s *Store) Count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.devs)
}
