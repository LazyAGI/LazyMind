package executorpolicy

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"lazymind/agentconnector/internal/localfile"
)

var providers = []string{"codex", "cursor", "workbuddy", "deepseek-harness"}

type Status struct {
	Provider          string `json:"provider"`
	Enabled           bool   `json:"enabled"`
	Installed         *bool  `json:"installed,omitempty"`
	Ready             *bool  `json:"ready,omitempty"`
	UnavailableReason string `json:"unavailable_reason,omitempty"`
	CLIPath           string `json:"cli_path,omitempty"`
	CLISource         string `json:"cli_source,omitempty"`
}

type Store struct {
	directory      string
	mu             sync.Mutex
	changed        chan struct{}
	probeRevisions map[string]uint64
}

func New(home string) (*Store, error) {
	home = strings.TrimSpace(home)
	if home == "" {
		return nil, errors.New("LazyMind home is required")
	}
	absolute, err := filepath.Abs(home)
	if err != nil {
		return nil, err
	}
	return &Store{
		directory:      filepath.Join(absolute, "executor-policy"),
		changed:        make(chan struct{}),
		probeRevisions: make(map[string]uint64),
	}, nil
}

func (s *Store) Enabled(provider string) (bool, error) {
	revision, err := s.ActivationRevision(provider)
	return revision != "", err
}

// ActivationRevision is empty when disabled and changes on each activation.
func (s *Store) ActivationRevision(provider string) (string, error) {
	path, err := s.providerPath(provider)
	if err != nil {
		return "", err
	}
	body, err := os.ReadFile(path + ".enabled")
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if len(body) == 0 {
		// Older versions marked an enabled executor with an empty file.
		return "legacy", nil
	}
	return string(body), nil
}

func (s *Store) SetEnabled(provider string, enabled bool) (Status, error) {
	path, err := s.providerPath(provider)
	if err != nil {
		return Status{}, err
	}
	enabledPath := path + ".enabled"
	if err := removeMarker(path + ".disabled"); err != nil {
		return Status{}, err
	}
	if !enabled {
		if err := removeMarker(enabledPath); err != nil {
			return Status{}, err
		}
		s.InvalidateProbe(provider)
		return Status{Provider: provider}, nil
	}
	if err := localfile.Write(enabledPath, []byte(rand.Text()), 0o600); err != nil {
		return Status{}, err
	}
	s.InvalidateProbe(provider)
	return Status{Provider: provider, Enabled: true}, nil
}

func (s *Store) Statuses(selected ...string) (map[string]Status, error) {
	if len(selected) == 0 {
		selected = providers
	}
	statuses := make(map[string]Status, len(selected))
	for _, provider := range selected {
		enabled, err := s.Enabled(provider)
		if err != nil {
			return nil, err
		}
		statuses[provider] = Status{Provider: provider, Enabled: enabled}
	}
	return statuses, nil
}

func (s *Store) Changes() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.changed
}

// ProbeRevision changes only for the affected provider.
func (s *Store) ProbeRevision(provider string) uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.probeRevisions[provider]
}

func (s *Store) InvalidateProbe(provider string) {
	s.mu.Lock()
	if provider != "" {
		s.probeRevisions[strings.ToLower(strings.TrimSpace(provider))]++
	}
	close(s.changed)
	s.changed = make(chan struct{})
	s.mu.Unlock()
}

func (s *Store) providerPath(provider string) (string, error) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	for _, supported := range providers {
		if provider == supported {
			return filepath.Join(s.directory, provider), nil
		}
	}
	return "", errors.New("unsupported external Agent provider")
}

func removeMarker(path string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
