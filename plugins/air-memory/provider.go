package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// A model name can exist on different providers with incompatible vectors.
func (m *Model) vectorID() string { return digest([]string{m.EmbeddingURL, m.EmbeddingModel}) }

func externalConfig() bool {
	return os.Getenv("AIR_MEMORY_BASE_URL") != "" || os.Getenv("AIR_MEMORY_EMBEDDING_URL") != ""
}

func validateModel(m *Model) error {
	if m.BaseURL != "" {
		if _, e := modelEndpoint(m.BaseURL, "/chat/completions"); e != nil {
			return errInvalid
		}
	}
	if m.EmbeddingURL != "" {
		if _, e := modelEndpoint(m.EmbeddingURL, "/embeddings"); e != nil || !safe(m.EmbeddingModel) || strings.TrimSpace(m.EmbeddingModel) == "" || len(m.EmbeddingModel) > 120 {
			return errInvalid
		}
	}
	return nil
}

// Keys are write-only. A changed URL never inherits the previous API key.
// Serialize replacements so the durable settings and live snapshot agree.
func (s *Store) configureProvider(data []byte) error {
	if externalConfig() {
		return errDenied
	}
	var m Model
	if len(data) > 16384 || json.Unmarshal(data, &m) != nil || validateModel(&m) != nil {
		return errInvalid
	}
	s.providerMu.Lock()
	defer s.providerMu.Unlock()
	old := s.model.Load()
	if m.BaseURL == "" {
		m.APIKey = ""
	} else if m.BaseURL == old.BaseURL && m.APIKey == "" {
		m.APIKey = old.APIKey
	}
	if m.EmbeddingURL == "" {
		m.EmbeddingKey = ""
		m.EmbeddingModel = ""
	} else if m.EmbeddingURL == old.EmbeddingURL && m.EmbeddingKey == "" {
		m.EmbeddingKey = old.EmbeddingKey
	}
	f, e := os.CreateTemp(s.dir, ".model-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if e = json.NewEncoder(f).Encode(m); e != nil {
		f.Close()
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	if e = os.Rename(f.Name(), filepath.Join(s.dir, "model.json")); e != nil {
		return e
	}
	s.model.Store(&m)
	return nil
}
