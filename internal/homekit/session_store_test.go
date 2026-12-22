package homekit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/AlexxIT/go2rtc/internal/app"
	"github.com/gofrs/flock"
)

func TestSessionStorePersistsInConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "go2rtc.yaml")
	const config = "# preserve these settings\nhomekit:\n  front:\n    pairings: [existing]\n"
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	originalPath := app.ConfigPath
	app.ConfigPath = path
	t.Cleanup(func() { app.ConfigPath = originalPath })

	store := newSessionStore(path)
	if store == nil {
		t.Fatal("could not open session store")
	}
	t.Cleanup(func() {
		_ = store.owner.Close()
		_ = os.Remove(store.owner.Path())
	})
	if newSessionStore(path) != nil {
		t.Fatal("another process could acquire the same config")
	}
	lock, busy := store.TryLockSession("camera-slot")
	if busy || lock == nil {
		t.Fatal("could not lock session")
	}
	if _, busy := store.TryLockSession("camera-slot"); !busy {
		t.Fatal("could acquire live session")
	}
	const id = "own-session-id!!"
	if err := lock.Save(id); err != nil {
		t.Fatal(err)
	}
	lock.Close()
	if err := store.owner.Close(); err != nil {
		t.Fatal(err)
	}
	contents, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(contents), config) || !strings.Contains(string(contents), "homekit_sessions:") {
		t.Fatalf("config settings or session state missing: %v", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatalf("expected only the config file: %v, %v", entries, err)
	}

	restarted := newSessionStore(path)
	if restarted == nil {
		t.Fatal("could not reopen session store")
	}
	t.Cleanup(func() { _ = restarted.owner.Close() })
	lock, busy = restarted.TryLockSession("camera-slot")
	if busy || lock == nil {
		t.Fatal("could not lock the persisted session")
	}
	defer lock.Close()
	if !lock.Owns(id) || lock.Owns("other-session!!!") {
		t.Fatal("session ownership was not preserved across restart")
	}

	legacyPath := filepath.Join(path+".homekit", "legacy-slot")
	if err := os.Mkdir(filepath.Dir(legacyPath), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(legacyPath, []byte(id), 0600); err != nil {
		t.Fatal(err)
	}
	previous := flock.New(legacyPath, flock.SetFlag(os.O_RDWR))
	if locked, err := previous.TryLock(); err != nil || !locked {
		t.Fatalf("could not lock the legacy record: %v", err)
	}
	t.Cleanup(func() { _ = previous.Close() })
	if _, busy := restarted.TryLockSession("legacy-slot"); !busy {
		t.Fatal("legacy reservation still belongs to a live process")
	}
	if err := previous.Close(); err != nil {
		t.Fatal(err)
	}
	migrated, busy := restarted.TryLockSession("legacy-slot")
	if busy || migrated == nil {
		t.Fatal("could not recover the legacy record")
	}
	defer migrated.Close()
	if !migrated.Owns(id) {
		t.Fatal("legacy session ownership was lost")
	}
}
