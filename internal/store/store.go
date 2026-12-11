package store

import (
	"crypto/cipher"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"
	"qingdb/internal/model"
)

const historyLimit = 500

var ErrConnectionNotFound = errors.New("connection not found")

type Store struct {
	mu  sync.RWMutex
	dir string
	key cipher.AEAD
}

func NewStore(baseDir string) (*Store, error) {
	if baseDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		baseDir = filepath.Join(home, ".qingdb")
	}
	if err := os.MkdirAll(baseDir, 0700); err != nil {
		return nil, err
	}
	key, err := localCipher(baseDir)
	if err != nil {
		return nil, err
	}
	return &Store{dir: baseDir, key: key}, nil
}

func (s *Store) Dir() string { return s.dir }

// WritePrivateJSON atomically replaces a JSON file in the store with mode 0600.
func (s *Store) WritePrivateJSON(name string, value any) error {
	if !filepath.IsLocal(name) || filepath.Base(name) != name {
		return errors.New("invalid store filename")
	}
	return putJSON(s.dir, name, value)
}

func (s *Store) ListConnections() ([]model.ConnectionDTO, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	items, err := readJSON[model.ConnectionConfig](s.dir, "connections.json")
	if err != nil {
		return nil, err
	}
	result := make([]model.ConnectionDTO, 0, len(items))
	for _, item := range items {
		result = append(result, item.DTO())
	}
	return result, nil
}

// GetConnection returns the credentials for backend use.
func (s *Store) GetConnection(id string) (model.ConnectionConfig, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	items, err := readJSON[model.ConnectionConfig](s.dir, "connections.json")
	if err != nil {
		return model.ConnectionConfig{}, err
	}
	index := connectionIndex(items, id)
	if index < 0 {
		return model.ConnectionConfig{}, ErrConnectionNotFound
	}
	return s.credentials(items[index], decrypt)
}

// ResolveConnection fills in explicitly retained credentials for a draft.
func (s *Store) ResolveConnection(input model.ConnectionDTO) (model.ConnectionConfig, error) {
	if input.ID == "" || !(input.KeepPassword || input.KeepSSHPassword || input.KeepSSHPassphrase) {
		return input.ConnectionConfig, nil
	}
	old, err := s.GetConnection(input.ID)
	if err != nil {
		return model.ConnectionConfig{}, err
	}
	return retainedCredentials(input, old), nil
}

func (s *Store) SaveConnection(input model.ConnectionDTO) (model.ConnectionDTO, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	items, err := readJSON[model.ConnectionConfig](s.dir, "connections.json")
	if err != nil {
		return model.ConnectionDTO{}, err
	}
	index := connectionIndex(items, input.ID)
	config, err := s.credentials(input.ConnectionConfig, encrypt)
	if err != nil {
		return model.ConnectionDTO{}, err
	}
	now := time.Now().UTC()
	config.CreatedAt = now
	config.UpdatedAt = now
	if index >= 0 {
		config.Password, config.SSH.Password, config.SSH.Passphrase = retainedPasswordFields(input, items[index], config)
		config.CreatedAt = items[index].CreatedAt
		config.UpdatedAt = now
	} else if config.ID == "" {
		config.ID = uuid.NewString()
	}
	if index < 0 {
		items = append(items, config)
	} else {
		items[index] = config
	}
	if err := putJSON(s.dir, "connections.json", items); err != nil {
		return model.ConnectionDTO{}, err
	}
	return config.DTO(), nil
}

func retainedCredentials(input model.ConnectionDTO, old model.ConnectionConfig) model.ConnectionConfig {
	config := input.ConnectionConfig
	config.Password, config.SSH.Password, config.SSH.Passphrase = retainedPasswordFields(input, old, config)
	return config
}

func retainedPasswordFields(input model.ConnectionDTO, old, next model.ConnectionConfig) (string, string, string) {
	if input.KeepPassword && input.Password == "" {
		next.Password = old.Password
	}
	if input.KeepSSHPassword && input.SSH.Password == "" {
		next.SSH.Password = old.SSH.Password
	}
	if input.KeepSSHPassphrase && input.SSH.Passphrase == "" {
		next.SSH.Passphrase = old.SSH.Passphrase
	}
	return next.Password, next.SSH.Password, next.SSH.Passphrase
}

func (s *Store) DeleteConnection(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	items, err := readJSON[model.ConnectionConfig](s.dir, "connections.json")
	if err != nil {
		return err
	}
	index := connectionIndex(items, id)
	if index < 0 {
		return ErrConnectionNotFound
	}
	return putJSON(s.dir, "connections.json", slices.Delete(items, index, index+1))
}

func (s *Store) DuplicateConnection(id string) (model.ConnectionDTO, error) {
	config, err := s.GetConnection(id)
	if err != nil {
		return model.ConnectionDTO{}, err
	}
	config.ID = ""
	config.Name += " (copy)"
	return s.SaveConnection(model.ConnectionDTO{ConnectionConfig: config})
}

func (s *Store) AppendHistory(item model.HistoryItem) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	items, err := readJSON[model.HistoryItem](s.dir, "history.json")
	if err != nil {
		return err
	}
	if item.ID == "" {
		item.ID = uuid.NewString()
	}
	if item.ExecutedAt == "" {
		item.ExecutedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	items = append(items, item)
	if len(items) > historyLimit {
		items = items[len(items)-historyLimit:]
	}
	return putJSON(s.dir, "history.json", items)
}

func (s *Store) ListHistory() ([]model.HistoryItem, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items, err := readJSON[model.HistoryItem](s.dir, "history.json")
	slices.Reverse(items)
	return items, err
}

func (s *Store) ClearHistory() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return putJSON(s.dir, "history.json", []model.HistoryItem{})
}

func connectionIndex(items []model.ConnectionConfig, id string) int {
	return slices.IndexFunc(items, func(c model.ConnectionConfig) bool { return c.ID == id })
}

func (s *Store) credentials(c model.ConnectionConfig, transform func(cipher.AEAD, string) (string, error)) (model.ConnectionConfig, error) {
	for _, field := range []*string{&c.Password, &c.SSH.Password, &c.SSH.Passphrase} {
		value, err := transform(s.key, *field)
		if err != nil {
			return model.ConnectionConfig{}, err
		}
		*field = value
	}
	return c, nil
}

func readJSON[T any](dir, name string) ([]T, error) {
	items := []T{}
	data, err := os.ReadFile(filepath.Join(dir, name))
	if errors.Is(err, os.ErrNotExist) {
		return items, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &items); err != nil {
		return nil, fmt.Errorf("read %s: %w", name, err)
	}
	return items, nil
}

func putJSON(dir, name string, value any) error {
	return writeAtomic(filepath.Join(dir, name), func(file *os.File) error {
		return json.NewEncoder(file).Encode(value)
	}, os.Rename)
}

func writeAtomic(path string, write func(*os.File) error, publish func(string, string) error) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".qingdb-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()

	if err := write(file); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return publish(file.Name(), path)
}
