package credentials

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/database"
)

func sample() *Credential {
	return &Credential{Name: "Development", Username: "alice", Provider: "gitlab", ServerURL: "https://GIT.example.org:443/"}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func testStore(t *testing.T) *Store {
	t.Helper()
	t.Setenv(keyFileEnv, "")
	conn, err := database.NewDatabase("boltdb", t.TempDir(), nil, false)
	must(t, err)
	must(t, conn.Open())
	t.Cleanup(func() { must(t, conn.Close()) })
	s := New(conn)
	must(t, s.Init())
	return s
}

func save(s *Store, c *Credential, token string) error {
	return s.conn.UpdateTx(func(tx portainer.Transaction) error { return s.Save(tx, c, token) })
}

func TestLifecycle(t *testing.T) {
	s := testStore(t)
	const token = "pat-for-lifecycle-test"
	c := sample()
	if save(s, c, "") == nil || save(s, c, "invalid\r\n") == nil {
		t.Fatal("accepted missing or invalid token")
	}
	c.History = []Event{{Action: "created", UserID: 1, Timestamp: 1234}}
	must(t, save(s, c, token))
	if c.ID <= 0 || c.Version != 1 {
		t.Fatal("missing ID or version")
	}
	info, err := os.Stat(filepath.Join(s.conn.GetStorePath(), keyFileName))
	must(t, err)
	if (runtime.GOOS != "windows" && info.Mode().Perm() != 0600) || info.Size() != keySize {
		t.Fatal("invalid generated key file")
	}
	raw, err := s.conn.GetRawBytes(bucket, s.conn.ConvertToKey(c.ID))
	must(t, err)
	if bytes.Contains(raw, []byte(token)) || !bytes.Contains(raw, []byte("sealedToken")) {
		t.Fatal("token was not encrypted")
	}
	s = New(s.conn)
	must(t, s.Init())
	stored, err := s.Read(s.conn, c.ID)
	must(t, err)
	if len(stored.History) != 1 || stored.History[0] != c.History[0] {
		t.Fatal("history lost")
	}
	meta, err := json.Marshal(stored)
	must(t, err)
	if bytes.Contains(meta, []byte(token)) || bytes.Contains(meta, []byte("sealedToken")) {
		t.Fatal("secret present in API metadata")
	}
	plain, err := s.Token(stored)
	must(t, err)
	if plain != token {
		t.Fatal("secret changed after reload")
	}
	stored.Name = "Renamed"
	stored.sealed = nil
	must(t, save(s, stored, ""))
	if stored.Version != 2 || !bytes.Equal(stored.sealed, c.sealed) {
		t.Fatal("metadata update did not preserve encrypted token")
	}
	must(t, save(s, stored, token))
	if stored.Version != 3 || bytes.Equal(stored.sealed, c.sealed) {
		t.Fatal("token rotation must use a fresh nonce")
	}
	stored.ServerURL = "https://other.example.org"
	if save(s, stored, "") == nil {
		t.Fatal("changed server without rotating")
	}
	if _, err := s.Token(stored); err == nil {
		t.Fatal("decrypted token under changed origin")
	}
	must(t, save(s, stored, "new-token"))
	second := sample()
	must(t, save(s, second, "another-token"))
	list, err := s.List(s.conn)
	must(t, err)
	if len(list) != 2 || list[0].Version != 4 || list[1].ID == list[0].ID {
		t.Fatal("wrong credentials listed")
	}
	plain, err = s.Token(&list[0])
	must(t, err)
	if plain != "new-token" {
		t.Fatal("wrong token after rotation")
	}
	list[0].ID = list[1].ID
	if _, err := s.Token(&list[0]); err == nil {
		t.Fatal("decrypted token under changed ID")
	}
	list[1].sealed[0] ^= 1
	if _, err := s.Token(&list[1]); err == nil {
		t.Fatal("tampered ciphertext accepted")
	}
	must(t, s.conn.UpdateTx(func(tx portainer.Transaction) error { return s.Delete(tx, c.ID) }))
	if _, err := s.Read(s.conn, c.ID); err == nil {
		t.Fatal("deleted credential remained readable")
	}
	if save(s, c, token) == nil {
		t.Fatal("update resurrected deleted credential")
	}
}

func TestRecordEvent(t *testing.T) {
	s := testStore(t)
	c := sample()
	must(t, save(s, c, "original-token"))
	must(t, s.conn.UpdateTx(func(tx portainer.Transaction) error {
		for i := range maxEvents + 2 {
			if err := s.RecordEvent(tx, c.ID, Event{Action: "tested", UserID: 4, Timestamp: int64(i)}); err != nil {
				return err
			}
		}
		return nil
	}))
	stored, err := s.Read(s.conn, c.ID)
	must(t, err)
	if stored.Version != c.Version || !bytes.Equal(c.sealed, stored.sealed) {
		t.Fatal("recording usage must preserve credential version and ciphertext")
	}
	if len(stored.History) != maxEvents || stored.History[0].Timestamp != 2 || stored.History[maxEvents-1].Timestamp != maxEvents+1 {
		t.Fatal("history must retain the latest 100 events in chronological order")
	}
	stored.History = append(stored.History, Event{Action: "updated"})
	must(t, save(s, stored, ""))
	if len(stored.History) != maxEvents || stored.History[maxEvents-1].Action != "updated" {
		t.Fatal("save must preserve the event limit")
	}
}

func TestLostOrReplacedKey(t *testing.T) {
	s := testStore(t)
	c := sample()
	must(t, save(s, c, "original-token"))
	path := filepath.Join(s.conn.GetStorePath(), keyFileName)
	key, err := os.ReadFile(path)
	must(t, err)
	must(t, os.Remove(path))
	for _, replacement := range [][]byte{nil, []byte("invalid"), bytes.Repeat([]byte{1}, keySize)} {
		if replacement != nil {
			must(t, os.WriteFile(path, replacement, 0600))
		}
		if _, err := s.Token(c); err == nil || save(s, sample(), "new-token") == nil || save(s, c, "new-token") == nil {
			t.Fatal("operation succeeded with lost or replaced key")
		}
		if _, err := os.Stat(path); replacement == nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal("regenerated lost key")
		}
	}
	must(t, os.WriteFile(path, key, 0600))
	plain, err := s.Token(c)
	must(t, err)
	if plain != "original-token" {
		t.Fatal("token changed despite failed saves")
	}
}

func TestExternalKey(t *testing.T) {
	s := testStore(t)
	path := filepath.Join(t.TempDir(), "external.key")
	t.Setenv(keyFileEnv, path)
	c := sample()
	if save(s, c, "test-token") == nil {
		t.Fatal("created missing external key")
	}
	must(t, os.WriteFile(path, bytes.Repeat([]byte{1}, keySize), 0400))
	must(t, save(s, c, "test-token"))
	if _, err := os.Stat(filepath.Join(s.conn.GetStorePath(), keyFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("used local key despite override")
	}
	_, err := s.Token(c)
	must(t, err)
}

func TestPrivateKeyPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows permissions use ACLs")
	}
	s := testStore(t)
	c := sample()
	must(t, save(s, c, "test-token"))
	path := filepath.Join(s.conn.GetStorePath(), keyFileName)
	must(t, os.Chmod(path, 0644))
	if _, err := s.Token(c); !errors.Is(err, errKey) {
		t.Fatal("accepted non-private key")
	}
	must(t, os.Chmod(path, 0600))
	must(t, os.Rename(path, path+".saved"))
	must(t, os.Symlink(path+".saved", path))
	if _, err := s.Token(c); !errors.Is(err, errKey) {
		t.Fatal("followed a symlink for a generated key")
	}
}

func TestRollbackKeepsPreviousCredential(t *testing.T) {
	s := testStore(t)
	c := sample()
	must(t, save(s, c, "original-token"))
	abort := errors.New("source update failed")
	err := s.conn.UpdateTx(func(tx portainer.Transaction) error {
		if err := s.Save(tx, c, "new-token"); err != nil {
			return err
		}
		return abort
	})
	if !errors.Is(err, abort) {
		t.Fatal("expected a rollback")
	}
	stored, err := s.Read(s.conn, c.ID)
	must(t, err)
	plain, err := s.Token(stored)
	must(t, err)
	if plain != "original-token" || stored.Version != 1 {
		t.Fatal("rotation committed despite failed transaction")
	}
}

func TestConcurrentKeyCreation(t *testing.T) {
	path := filepath.Join(t.TempDir(), keyFileName)
	var workers sync.WaitGroup
	keys := make(chan string, 12)
	for range cap(keys) {
		workers.Go(func() {
			if err := createKey(path); err != nil {
				t.Error(err)
				return
			}
			key, err := os.ReadFile(path)
			if err != nil {
				t.Error(err)
				return
			}
			keys <- string(key)
		})
	}
	workers.Wait()
	close(keys)
	b, err := os.ReadFile(path)
	must(t, err)
	for key := range keys {
		if len(key) != keySize || key != string(b) {
			t.Fatal("partially written or replaced key")
		}
	}
}

func TestExternalKeyValidation(t *testing.T) {
	s := testStore(t)
	dir := t.TempDir()
	// Directory instead of regular file must be rejected.
	t.Setenv(keyFileEnv, dir)
	if save(s, sample(), "test-token") == nil {
		t.Fatal("accepted directory as external key")
	}
	// Oversized file must be rejected without reading unbounded content.
	oversized := filepath.Join(dir, "oversized.key")
	must(t, os.WriteFile(oversized, bytes.Repeat([]byte{2}, keySize*2), 0400))
	t.Setenv(keyFileEnv, oversized)
	if save(s, sample(), "test-token") == nil {
		t.Fatal("accepted oversized external key")
	}
	// Valid symlinked key (e.g. Kubernetes Secret mount) must work with group-read (0440),
	// while world-readable (0444) must be rejected on Unix.
	realKey := filepath.Join(dir, "real.key")
	linkKey := filepath.Join(dir, "link.key")
	must(t, os.WriteFile(realKey, bytes.Repeat([]byte{3}, keySize), 0440))
	if runtime.GOOS != "windows" {
		must(t, os.Symlink(realKey, linkKey))
		t.Setenv(keyFileEnv, linkKey)
		c := sample()
		must(t, save(s, c, "test-token"))
		must(t, os.Chmod(realKey, 0444))
		if _, err := s.Token(c); !errors.Is(err, errKey) {
			t.Fatal("accepted world-readable external key")
		}
		must(t, os.Chmod(realKey, 0440))
		plain, err := s.Token(c)
		must(t, err)
		if plain != "test-token" {
			t.Fatal("failed to read valid external symlink key")
		}
	}
}

func TestRemoveUserAndTeamAccess(t *testing.T) {
	s := testStore(t)
	c := sample()
	c.UserAccesses = []portainer.UserID{2, 5, 2}
	c.TeamAccesses = []portainer.TeamID{3, 7, 3}
	must(t, save(s, c, "original-token"))
	if len(c.UserAccesses) != 2 || len(c.TeamAccesses) != 2 {
		t.Fatalf("expected deduplicated grants, got users=%v teams=%v", c.UserAccesses, c.TeamAccesses)
	}
	versionBefore := c.Version
	sealedBefore := append([]byte(nil), c.sealed...)

	must(t, s.conn.UpdateTx(func(tx portainer.Transaction) error {
		if err := s.RemoveUserAccess(tx, 2); err != nil {
			return err
		}
		return s.RemoveTeamAccess(tx, 7)
	}))

	stored, err := s.Read(s.conn, c.ID)
	must(t, err)
	if stored.Version != versionBefore || !bytes.Equal(stored.sealed, sealedBefore) {
		t.Fatal("pruning deleted grants must preserve version and ciphertext")
	}
	if len(stored.UserAccesses) != 1 || stored.UserAccesses[0] != 5 {
		t.Fatalf("unexpected user accesses after prune: %v", stored.UserAccesses)
	}
	if len(stored.TeamAccesses) != 1 || stored.TeamAccesses[0] != 3 {
		t.Fatalf("unexpected team accesses after prune: %v", stored.TeamAccesses)
	}
}
