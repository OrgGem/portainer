package s3backup

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/portainer/portainer/api/backup"
	"github.com/portainer/portainer/api/crypto"
	"github.com/portainer/portainer/api/http/offlinegate"
	"github.com/portainer/portainer/pkg/fips"
	"github.com/stretchr/testify/require"
)

func init() {
	fips.InitFIPS(false)
}

// passphraseFile points the service at a passphrase file holding content.
func passphraseFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "backup-password")
	require.NoError(t, os.WriteFile(path, []byte(content), 0600))
	t.Setenv(passphraseFileEnv, path)
	return path
}

// newServiceReadingPassphraseFile keeps the real passphrase lookup.
func newServiceReadingPassphraseFile(t *testing.T) *Service {
	t.Helper()
	service := newServiceWithArchive(t, newServiceTestStore(t))
	service.passphrase = readPassphrase
	return service
}

func recordUploads(service *Service) *[][]byte {
	uploads := &[][]byte{}
	service.upload = func(_ context.Context, _ Configuration, path string) (string, error) {
		body, err := os.ReadFile(path)
		*uploads = append(*uploads, body)
		return filepath.Base(path), err
	}
	return uploads
}

func TestExecuteUploadsAnArchiveEncryptedWithThePassphraseFile(t *testing.T) {
	passphraseFile(t, "correct horse battery staple\n")
	store := newServiceTestStore(t)
	// The real archive builder, so that the encryption itself is exercised.
	service := NewService(store, offlinegate.NewOfflineGate(), t.TempDir())
	uploads := recordUploads(service)

	saved, err := service.Save(testConfiguration())
	require.NoError(t, err)
	require.True(t, saved.EncryptionConfigured)

	run, err := service.Execute(context.Background())
	require.NoError(t, err)
	require.True(t, run.Encrypted)
	require.Equal(t, ".encrypted", filepath.Ext(run.Key))
	require.Len(t, *uploads, 1)

	encrypted := filepath.Join(t.TempDir(), "archive")
	require.NoError(t, os.WriteFile(encrypted, (*uploads)[0], 0600))
	file, err := os.Open(encrypted)
	require.NoError(t, err)
	defer file.Close()
	plain, err := crypto.AesDecrypt(file, []byte("correct horse battery staple"))
	require.NoError(t, err, "the trailing newline of the file is not part of the passphrase")
	require.NotNil(t, plain)
}

func TestSaveRequiresAPassphraseForANewDestinationOrSchedule(t *testing.T) {
	t.Setenv(passphraseFileEnv, "")
	service := newServiceReadingPassphraseFile(t)

	_, err := service.Save(testConfiguration())
	require.ErrorIs(t, err, ErrPassphraseRequired)

	disabled := testConfiguration()
	disabled.Enabled = false
	_, err = service.Save(disabled)
	require.ErrorIs(t, err, ErrPassphraseRequired, "a new destination could be used by Backup now")
}

// A schedule saved before passphrases existed keeps running, visibly
// unencrypted, and can still be turned off.
func TestExistingScheduleContinuesUnencrypted(t *testing.T) {
	t.Setenv(passphraseFileEnv, "")
	service := newServiceReadingPassphraseFile(t)
	require.NoError(t, service.updateState(func(current *state) error {
		current.Configuration = testConfiguration()
		return nil
	}))
	recordUploads(service)

	settings, err := service.Get()
	require.NoError(t, err)
	require.False(t, settings.EncryptionConfigured)

	run, err := service.Execute(context.Background())
	require.NoError(t, err)
	require.False(t, run.Encrypted)

	disabled := testConfiguration()
	disabled.Enabled = false
	_, err = service.Save(disabled)
	require.NoError(t, err)
}

func TestExecuteNeverFallsBackToAnUnencryptedUpload(t *testing.T) {
	for name, breakIt := range map[string]func(t *testing.T, path string){
		"variable removed": func(t *testing.T, _ string) { t.Setenv(passphraseFileEnv, "") },
		"file removed":     func(t *testing.T, path string) { require.NoError(t, os.Remove(path)) },
		"file emptied":     func(t *testing.T, path string) { require.NoError(t, os.WriteFile(path, []byte("\n"), 0600)) },
	} {
		t.Run(name, func(t *testing.T) {
			path := passphraseFile(t, "secret")
			service := newServiceReadingPassphraseFile(t)
			uploads := recordUploads(service)
			_, err := service.Save(testConfiguration())
			require.NoError(t, err)

			breakIt(t, path)

			run, err := service.Execute(context.Background())
			require.Error(t, err)
			require.Equal(t, "failed", run.Status)
			require.Empty(t, *uploads)

			settings, err := service.Get()
			require.NoError(t, err)
			require.Equal(t, &run, settings.LastRun, "the failure must be visible")
		})
	}
}

func TestAnEncryptedRunLocksAnExistingScheduleToEncryption(t *testing.T) {
	passphraseFile(t, "secret")
	service := newServiceReadingPassphraseFile(t)
	require.NoError(t, service.updateState(func(current *state) error {
		current.Configuration = testConfiguration()
		return nil
	}))
	uploads := recordUploads(service)

	run, err := service.Execute(context.Background())
	require.NoError(t, err)
	require.True(t, run.Encrypted)

	t.Setenv(passphraseFileEnv, "")
	run, err = service.Execute(context.Background())
	require.ErrorIs(t, err, ErrPassphraseRequired)
	require.Equal(t, "failed", run.Status)
	require.Len(t, *uploads, 1)
}

// The first encrypted archive of an earlier schedule must already carry the
// requirement: it is what a replacement server is restored from.
func TestRestoringTheFirstEncryptedBackupKeepsEncryptionRequired(t *testing.T) {
	passphraseFile(t, "secret")
	store := newServiceTestStore(t)
	service := NewService(store, offlinegate.NewOfflineGate(), store.GetConnection().GetStorePath())
	require.NoError(t, service.updateState(func(current *state) error {
		current.Configuration = testConfiguration()
		return nil
	}))
	uploads := recordUploads(service)

	_, err := service.Execute(context.Background())
	require.NoError(t, err)
	require.Len(t, *uploads, 1)

	// Restore it on a new server that has no passphrase configured yet.
	restored := newServiceTestStore(t)
	restoredPath := restored.GetConnection().GetStorePath()
	require.NoError(t, backup.RestoreArchive(bytes.NewReader((*uploads)[0]), "secret", restoredPath, offlinegate.NewOfflineGate(), restored, func() {}))
	_, err = restored.Open()
	require.NoError(t, err)
	t.Setenv(passphraseFileEnv, "")

	replacement := NewService(restored, offlinegate.NewOfflineGate(), restoredPath)
	replacementUploads := recordUploads(replacement)
	run, err := replacement.Execute(context.Background())
	require.ErrorIs(t, err, ErrPassphraseRequired)
	require.Equal(t, "failed", run.Status)
	require.Empty(t, *replacementUploads, "nothing may be uploaded unencrypted")
}

// The settings screen must be able to tell a schedule that uploads plaintext
// from one that is failing.
func TestSettingsReportWhetherUploadsAreBlocked(t *testing.T) {
	legacy := func(t *testing.T) *Service {
		service := newServiceReadingPassphraseFile(t)
		require.NoError(t, service.updateState(func(current *state) error {
			current.Configuration = testConfiguration()
			return nil
		}))
		return service
	}
	check := func(t *testing.T, service *Service, configured, blocked bool) {
		t.Helper()
		settings, err := service.Get()
		require.NoError(t, err)
		require.Equal(t, configured, settings.EncryptionConfigured, "encryptionConfigured")
		require.Equal(t, blocked, settings.UploadsBlocked, "uploadsBlocked")
	}

	t.Run("earlier schedule without a passphrase uploads unencrypted", func(t *testing.T) {
		t.Setenv(passphraseFileEnv, "")
		check(t, legacy(t), false, false)
	})

	t.Run("earlier schedule with an unreadable passphrase file fails", func(t *testing.T) {
		t.Setenv(passphraseFileEnv, filepath.Join(t.TempDir(), "missing"))
		check(t, legacy(t), false, true)
	})

	t.Run("required passphrase removed", func(t *testing.T) {
		passphraseFile(t, "secret")
		service := newServiceReadingPassphraseFile(t)
		_, err := service.Save(testConfiguration())
		require.NoError(t, err)
		check(t, service, true, false)

		t.Setenv(passphraseFileEnv, "")
		check(t, service, false, true)

		disabled := testConfiguration()
		disabled.Enabled = false
		saved, err := service.Save(disabled)
		require.NoError(t, err)
		require.True(t, saved.UploadsBlocked, "Backup now would still fail")
	})
}
