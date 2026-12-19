package store

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"sync"
)

// FlowKeyManager persists bidirectional integer-Tag <-> Android-flowKey mappings in FlowKeyList.json,
// matching Samsung.SamsungFlow.Notification.Managers.FlowKeyManager.
type FlowKeyManager struct {
	mu       sync.Mutex
	path     string
	tagToKey map[string]string
	keyToTag map[string]string
	nextTag  int
}

// LoadFlowKeyManager loads FlowKeyList.json from path (or starts empty if not yet created).
func LoadFlowKeyManager(path string) (*FlowKeyManager, error) {
	m := &FlowKeyManager{
		path:     path,
		tagToKey: make(map[string]string),
		keyToTag: make(map[string]string),
		nextTag:  1,
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return m, nil
		}
		return nil, err
	}
	if err := json.Unmarshal(raw, &m.tagToKey); err != nil {
		return nil, err
	}
	for tag, key := range m.tagToKey {
		m.keyToTag[key] = tag
		if n, nErr := strconv.Atoi(tag); nErr == nil && n >= m.nextTag {
			m.nextTag = n + 1
		}
	}
	return m, nil
}

// GetOrAssignTag returns the persistent numeric Tag string for flowKey, allocating and saving one if new.
func (m *FlowKeyManager) GetOrAssignTag(flowKey string) string {
	if flowKey == "" {
		return ""
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if tag, ok := m.keyToTag[flowKey]; ok {
		return tag
	}
	tag := strconv.Itoa(m.nextTag)
	m.nextTag++
	m.tagToKey[tag] = flowKey
	m.keyToTag[flowKey] = tag
	_ = m.saveLocked()
	return tag
}

// GetFlowKey resolves a Tag string back to its Android flowKey.
func (m *FlowKeyManager) GetFlowKey(tag string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.tagToKey[tag]
}

// GetTag returns the existing Tag for flowKey without allocating a new one.
func (m *FlowKeyManager) GetTag(flowKey string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.keyToTag[flowKey]
}

func (m *FlowKeyManager) saveLocked() error {
	if m.path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(m.path), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(m.tagToKey, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomicPrivate(m.path, raw)
}
