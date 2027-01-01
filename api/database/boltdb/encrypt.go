package boltdb

import (
	"errors"
	"fmt"
	"os"

	"github.com/portainer/portainer/api/filesystem"
	"github.com/portainer/portainer/api/logs"

	"github.com/rs/zerolog/log"
	bolt "go.etcd.io/bbolt"
)

// EncryptDatabase replaces the plaintext database, which must be closed, with an
// encrypted copy of every bucket, record and sequence. Records are copied as they
// are, so none is lost for being of a kind this code does not know. The plaintext
// file is removed only after the copy is complete.
func (connection *DbConnection) EncryptDatabase() error {
	if connection.EncryptionKey == nil {
		return errors.New("no database encryption key is loaded")
	}
	if err := connection.SetEncrypted(true); err != nil {
		return err
	}

	source := filesystem.JoinPaths(connection.Path, DatabaseFileName)
	target := filesystem.JoinPaths(connection.Path, EncryptedDatabaseFileName)
	partial := target + ".partial"

	if err := os.Remove(partial); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("failed to remove an incomplete encrypted database: %w", err)
	}
	if err := connection.encryptCopy(partial, source); err != nil {
		return errors.Join(fmt.Errorf("failed to copy the database: %w", err), os.RemoveAll(partial))
	}
	if err := os.Rename(partial, target); err != nil {
		return fmt.Errorf("failed to put the encrypted database in place: %w", err)
	}
	if err := os.Remove(source); err != nil {
		log.Error().Err(err).Str("filename", source).Msg("failed to remove the unencrypted database, remove it before restarting")
		return err
	}

	return nil
}

func (connection *DbConnection) encryptCopy(target, source string) (err error) {
	from, err := bolt.Open(source, 0o600, connection.boltOptions(true))
	if err != nil {
		return err
	}
	defer logs.CloseAndLogErr(from)

	to, err := bolt.Open(target, 0o600, connection.boltOptions(false))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, to.Close()) }()

	return from.View(func(read *bolt.Tx) error {
		return to.Update(func(write *bolt.Tx) error {
			return read.ForEach(func(name []byte, bucket *bolt.Bucket) error {
				copied, err := write.CreateBucket(name)
				if err != nil {
					return err
				}
				if err := copied.SetSequence(bucket.Sequence()); err != nil {
					return err
				}
				return bucket.ForEach(func(k, v []byte) error {
					if bucket.Bucket(k) != nil {
						return fmt.Errorf("bucket %q holds a nested bucket", name)
					}
					return copied.Put(k, encrypt(v, connection.gcm))
				})
			})
		})
	})
}
