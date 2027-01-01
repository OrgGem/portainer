package datastore

import (
	"errors"
	"fmt"
	"io"

	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
	portainerErrors "github.com/portainer/portainer/api/dataservices/errors"

	"github.com/rs/zerolog/log"
)

// NewStore initializes a new Store and the associated services
func NewStore(cliFlags *portainer.CLIFlags, fileService portainer.FileService, connection portainer.Connection) *Store {
	return &Store{
		flags:       cliFlags,
		fileService: fileService,
		connection:  connection,
	}
}

// Open opens and initializes the BoltDB database.
func (store *Store) Open() (newStore bool, err error) {
	encryptionReq, err := store.connection.NeedsEncryptionMigration()
	if err != nil {
		return false, err
	}

	if encryptionReq {
		// NeedsEncryptionMigration() sets encrypted=true as a side effect when a key exists.
		// We need to set it back to false so GetDatabaseFilePath() returns the path to the
		// actual unencrypted file (portainer.db) that we want to back up.
		if err := store.connection.SetEncrypted(false); err != nil {
			return false, err
		}

		// Use backupDBFile directly since connection isn't open yet
		// and we don't want to trigger the close/open cycle of Backup()
		backupFilename, err := store.backupDBFile("")
		if err != nil {
			return false, fmt.Errorf("failed to backup database prior to encrypting: %w", err)
		}

		// The unencrypted database is left in place unless the whole copy succeeds.
		log.Info().Str("backup", backupFilename).Msg("encrypting database")
		if err := store.connection.EncryptDatabase(); err != nil {
			return false, fmt.Errorf("failed to encrypt the database: %w", err)
		}
		log.Info().Msg("database successfully encrypted")
	}

	if err := store.connection.Open(); err != nil {
		return false, err
	}

	if err := store.initServices(); err != nil {
		return false, err
	}

	// If no settings object exists then assume we have a new store
	if _, err := store.SettingsService.Settings(); err != nil {
		if store.IsErrObjectNotFound(err) {
			return true, nil
		}

		return false, err
	}

	return false, nil
}

func (store *Store) Close() error {
	return store.connection.Close()
}

func (store *Store) UpdateTx(fn func(dataservices.DataStoreTx) error) error {
	return store.connection.UpdateTx(func(tx portainer.Transaction) error {
		return fn(&StoreTx{store: store, tx: tx})
	})
}

func (store *Store) ViewTx(fn func(dataservices.DataStoreTx) error) error {
	return store.connection.ViewTx(func(tx portainer.Transaction) error {
		return fn(&StoreTx{store: store, tx: tx})
	})
}

// BackupTo backs up db to a provided writer.
// It does hot backup and doesn't block other database reads and writes
func (store *Store) BackupTo(w io.Writer) error {
	return store.connection.BackupTo(w)
}

// CheckCurrentEdition checks if current edition is community edition
func (store *Store) CheckCurrentEdition() error {
	if store.edition() != portainer.Edition {
		return portainerErrors.ErrWrongDBEdition
	}

	return nil
}

func (store *Store) edition() portainer.SoftwareEdition {
	edition, err := store.VersionService.Edition()
	if store.IsErrObjectNotFound(err) {
		edition = portainer.PortainerCE
	}

	return edition
}

// TODO: move the use of this to dataservices.IsErrObjectNotFound()?
func (store *Store) IsErrObjectNotFound(e error) bool {
	return errors.Is(e, portainerErrors.ErrObjectNotFound)
}

func (store *Store) Connection() portainer.Connection {
	return store.connection
}

func (store *Store) Rollback(force bool) error {
	return store.connectionRollback(force)
}
