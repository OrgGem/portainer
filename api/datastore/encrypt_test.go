package datastore

import (
	"os"
	"path/filepath"
	"testing"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/database"
	"github.com/portainer/portainer/api/database/boltdb"
	"github.com/portainer/portainer/api/filesystem"

	"github.com/stretchr/testify/require"
	bolt "go.etcd.io/bbolt"
)

// Turning on database encryption for an existing install must keep every record,
// including the ones that a database export does not carry.
func TestOpenEncryptsAnExistingDatabase(t *testing.T) {
	dir := t.TempDir()
	files, err := filesystem.NewService(dir, "")
	require.NoError(t, err)
	image := portainer.DefaultKubectlShellImage
	key := []byte("apassphrasewhichneedstobe32bytes")

	open := func(key []byte) *Store {
		t.Helper()
		conn, err := database.NewDatabase("boltdb", dir, key, false)
		require.NoError(t, err)
		store := NewStore(&portainer.CLIFlags{KubectlShellImage: &image}, files, conn)
		_, err = store.Open()
		require.NoError(t, err)
		return store
	}

	records := []struct{ bucket, key string }{
		{portainer.LogExportBucket, "k"},
		{portainer.TrafficBucket, "k"},
		{portainer.VaultConnectionBucket, "k"},
		{"gitDeploymentRuns", "k"},
		{"settings", "docker-resource-policies-v1"},
		{"added_by_a_later_version", "k"},
	}
	store := open(nil)
	require.NoError(t, store.Init())
	for _, record := range records {
		require.NoError(t, store.connection.SetServiceName(record.bucket))
		require.NoError(t, store.connection.UpdateObject(record.bucket, []byte(record.key), map[string]string{"secret": "plain-text-marker"}))
	}
	require.NoError(t, store.Tag().Create(&portainer.Tag{Name: "first"}))
	settings, err := store.Settings().Settings()
	require.NoError(t, err)
	require.NoError(t, store.Close())

	store = open(key)
	require.NoFileExists(t, filesystem.JoinPaths(dir, boltdb.DatabaseFileName))
	for _, record := range records {
		var out map[string]string
		require.NoError(t, store.connection.GetObject(record.bucket, []byte(record.key), &out), record.bucket)
		require.Equal(t, "plain-text-marker", out["secret"])
	}
	migrated, err := store.Settings().Settings()
	require.NoError(t, err)
	require.Equal(t, settings, migrated)
	// Sequences survive, so a new object does not take the ID of an old one.
	second := &portainer.Tag{Name: "second"}
	require.NoError(t, store.Tag().Create(second))
	require.Equal(t, portainer.TagID(2), second.ID)
	require.NoError(t, store.Close())

	data, err := os.ReadFile(filesystem.JoinPaths(dir, boltdb.EncryptedDatabaseFileName))
	require.NoError(t, err)
	require.NotContains(t, string(data), "plain-text-marker")
}

func TestFailedEncryptionKeepsTheDatabase(t *testing.T) {
	dir := t.TempDir()
	source := filesystem.JoinPaths(dir, boltdb.DatabaseFileName)
	db, err := bolt.Open(source, 0o600, nil)
	require.NoError(t, err)
	require.NoError(t, db.Update(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucket([]byte("outer"))
		if err != nil {
			return err
		}
		_, err = b.CreateBucket([]byte("inner"))
		return err
	}))
	require.NoError(t, db.Close())
	before, err := os.ReadFile(source)
	require.NoError(t, err)

	conn := &boltdb.DbConnection{Path: dir, EncryptionKey: []byte("apassphrasewhichneedstobe32bytes")}
	require.ErrorContains(t, conn.EncryptDatabase(), "nested bucket")

	after, err := os.ReadFile(source)
	require.NoError(t, err)
	require.Equal(t, before, after)
	left, err := filepath.Glob(filesystem.JoinPaths(dir, "*.edb*"))
	require.NoError(t, err)
	require.Empty(t, left)
}
