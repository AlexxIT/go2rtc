package homekit

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"github.com/AlexxIT/go2rtc/internal/app"
	"github.com/AlexxIT/go2rtc/pkg/hap/camera"
	"github.com/AlexxIT/go2rtc/pkg/yaml"
	"github.com/gofrs/flock"
)

const sessionConfigKey = "homekit_sessions"

var loadSessionStore = sync.OnceValue(func() camera.SessionStore {
	if store := newSessionStore(app.ConfigPath); store != nil {
		return store
	}
	return nil
})

func newSessionStore(path string) *sessionStore {
	if path == "" {
		return nil
	}

	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	}
	// Only one process with this config performs session recovery. This file
	// is an OS lock in the temporary directory and contains no session data.
	name := fmt.Sprintf("go2rtc-homekit-%x.lock", sha256.Sum256([]byte(path)))
	owner := flock.New(filepath.Join(os.TempDir(), name))
	locked, err := owner.TryLock()
	if !locked || err != nil {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		_ = owner.Close()
		return nil
	}
	var config struct {
		Sessions map[string]string `yaml:"homekit_sessions"`
	}
	if yaml.Unmarshal(data, &config) != nil {
		_ = owner.Close()
		return nil
	}
	if config.Sessions == nil {
		config.Sessions = make(map[string]string)
	}
	return &sessionStore{path: path, owner: owner, ids: config.Sessions, active: make(map[string]bool)}
}

type sessionStore struct {
	path   string
	owner  *flock.Flock
	mu     sync.Mutex
	ids    map[string]string
	active map[string]bool
}

func (s *sessionStore) TryLockSession(key string) (camera.SessionLock, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active[key] {
		return nil, true
	}
	lock := &sessionLock{store: s, key: key}
	// An older build can still hold an existing reservation file. Keep its
	// lock through recovery and read its pre-update ID as a migration fallback.
	legacyPath := filepath.Join(s.path+".homekit", key)
	legacyID, err := os.ReadFile(legacyPath)
	if !errors.Is(err, os.ErrNotExist) {
		legacyLock := flock.New(legacyPath, flock.SetFlag(os.O_RDWR))
		locked, err := legacyLock.TryLock()
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, false
		}
		if err == nil && !locked {
			return nil, true
		}
		if locked {
			lock.legacyLock = legacyLock
			if len(legacyID) == 16 {
				lock.legacyID = string(legacyID)
			}
		}
	}
	s.active[key] = true
	return lock, false
}

type sessionLock struct {
	store      *sessionStore
	key        string
	legacyLock *flock.Flock
	legacyID   string
}

func (l *sessionLock) Owns(id string) bool {
	l.store.mu.Lock()
	defer l.store.mu.Unlock()
	return l.store.ids[l.key] == hex.EncodeToString([]byte(id)) || l.legacyID == id
}

func (l *sessionLock) Save(id string) error {
	value := hex.EncodeToString([]byte(id))
	if err := app.PatchConfigAtomic([]string{sessionConfigKey, l.key}, value); err != nil {
		return err
	}
	l.store.mu.Lock()
	l.store.ids[l.key] = value
	l.store.mu.Unlock()
	return nil
}

func (l *sessionLock) Close() {
	if l.legacyLock != nil {
		_ = l.legacyLock.Close()
	}
	l.store.mu.Lock()
	delete(l.store.active, l.key)
	l.store.mu.Unlock()
}
