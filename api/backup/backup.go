package backup

import (
	"fmt"
	"os"
	"time"

	"github.com/portainer/portainer/api/archive"
	"github.com/portainer/portainer/api/crypto"
	"github.com/portainer/portainer/api/dataservices"
	"github.com/portainer/portainer/api/filesystem"
	"github.com/portainer/portainer/api/http/offlinegate"
	"github.com/portainer/portainer/api/logs"
	"github.com/portainer/portainer/pkg/fips"

	"github.com/pkg/errors"
	"github.com/rs/zerolog/log"
)

var filesToBackup = []string{
	"certs",
	"chisel",
	"compose",
	"config.json",
	"custom_templates",
	"edge_jobs",
	"edge_stacks",
	"extensions",
	"portainer.key",
	"portainer.pub",
	"tls",
}

// Creates a tar.gz system archive and encrypts it if password is not empty. Returns a path to the archive file.
func CreateBackupArchive(password string, gate *offlinegate.OfflineGate, datastore dataservices.DataStore, filestorePath string) (_ string, err error) {
	// Checked before anything is copied so the offline gate is not taken for a
	// backup that cannot be produced.
	if err := RequireEncryptionInFIPSMode(password, fips.FIPSMode()); err != nil {
		return "", err
	}
	backupDirPath, err := backupDatabaseAndFilesystem(gate, datastore, filestorePath)
	if err != nil {
		return "", err
	}
	defer func() {
		if err != nil {
			if cleanupErr := os.RemoveAll(backupDirPath); cleanupErr != nil {
				log.Warn().Err(cleanupErr).Msg("failed to remove incomplete backup")
			}
		}
	}()

	archivePath, err := archive.TarGzDir(backupDirPath)
	if err != nil {
		return "", errors.Wrap(err, "Failed to make an archive")
	}

	if password != "" {
		archivePath, err = encrypt(archivePath, password)
		if err != nil {
			return "", errors.Wrap(err, "Failed to encrypt backup with the password")
		}
	}

	return archivePath, nil
}

func backupDatabaseAndFilesystem(gate *offlinegate.OfflineGate, datastore dataservices.DataStore, filestorePath string) (_ string, err error) {
	unlock := gate.Lock()
	defer unlock()

	backupParent := filesystem.JoinPaths(filestorePath, "backup")
	if err := os.MkdirAll(backupParent, 0o700); err != nil {
		return "", errors.Wrap(err, "Failed to create backup dir")
	}
	backupDirPath, err := os.MkdirTemp(backupParent, time.Now().Format("2006-01-02_15-04-05-"))
	if err != nil {
		return "", errors.Wrap(err, "Failed to create backup dir")
	}
	defer func() {
		if err != nil {
			if cleanupErr := os.RemoveAll(backupDirPath); cleanupErr != nil {
				log.Warn().Err(cleanupErr).Msg("failed to remove incomplete backup")
			}
		}
	}()

	// new export
	exportFilename := filesystem.JoinPaths(backupDirPath, fmt.Sprintf("export-%d.json", time.Now().Unix()))

	if err := datastore.Export(exportFilename); err != nil {
		log.Error().Err(err).Str("filename", exportFilename).Msg("failed to export")
	} else {
		log.Debug().Str("filename", exportFilename).Msg("file exported")
	}

	if err := backupDb(backupDirPath, datastore); err != nil {
		return "", errors.Wrap(err, "Failed to backup database")
	}
	if err := backupStackConfigurations(backupDirPath, datastore); err != nil {
		return "", errors.Wrap(err, "Failed to backup stack configuration revisions")
	}

	for _, filename := range filesToBackup {
		if err := filesystem.CopyPath(filesystem.JoinPaths(filestorePath, filename), backupDirPath); err != nil {
			return "", errors.Wrap(err, "Failed to create backup file")
		}
	}

	return backupDirPath, nil
}

func backupDb(backupDirPath string, datastore dataservices.DataStore) error {
	dbFileName := datastore.Connection().GetDatabaseFileName()

	f, err := os.Create(filesystem.JoinPaths(backupDirPath, dbFileName))
	if err != nil {
		return fmt.Errorf("failed to create database backup file: %w", err)
	}
	err = filesystem.RunWithTimeout(dbFileName, filesystem.BackupTimeout, func() error {
		return datastore.BackupTo(f)
	})
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

func encrypt(path string, passphrase string) (string, error) {
	in, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer logs.CloseAndLogErr(in)

	outFileName := path + ".encrypted"
	out, err := os.Create(outFileName)
	if err != nil {
		return "", err
	}

	err = crypto.AesEncrypt(in, out, []byte(passphrase))
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	return outFileName, err
}
