package credentials

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

const (
	keyFileEnv  = "PORTAINER_GIT_CREDENTIAL_KEY_FILE"
	keyFileName = "git-credentials.key"
	keySize     = 32
)

var errKey = errors.New("Git credential encryption key is missing or invalid")
var errDecrypt = errors.New("cannot decrypt Git credential with the configured key")

// createKey publishes a complete key without replacing a concurrent creator's
// key. A crash before the link leaves at most a private, unused temporary file.
func createKey(path string) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".git-credentials-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	var key [keySize]byte
	rand.Read(key[:])
	defer clear(key[:])
	_, err = f.Write(key[:])
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err := os.Link(f.Name(), path); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	// Persist the directory entry before the caller commits encrypted data.
	if runtime.GOOS != "windows" {
		dir, err := os.Open(filepath.Dir(path))
		if err != nil {
			return err
		}
		defer dir.Close()
		return dir.Sync()
	}
	return nil
}

// An externally provisioned key is never generated, modified or replaced.
// Automatic generation is allowed only while the credential bucket is empty.
func (s *Store) cipher(empty bool) (cipher.AEAD, error) {
	path := os.Getenv(keyFileEnv)
	if path == "" {
		if s.conn.GetStorePath() == "" {
			return nil, errKey
		}
		path = filepath.Join(s.conn.GetStorePath(), keyFileName)
		info, err := os.Lstat(path)
		if empty && errors.Is(err, os.ErrNotExist) {
			if err := createKey(path); err != nil {
				return nil, errKey
			}
			info, err = os.Lstat(path)
		}
		if err != nil || !info.Mode().IsRegular() || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
			return nil, errKey
		}
	}
	key, err := os.ReadFile(path)
	defer clear(key)
	if err != nil || len(key) != keySize {
		return nil, errKey
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, errKey
	}
	return cipher.NewGCMWithRandomNonce(block)
}

// Bind each token to a single record and server, even in an unencrypted DB.
func (c *Credential) associatedData() []byte {
	return fmt.Appendf(nil, "git-credentials/v1/%d/%s", c.ID, c.ServerURL)
}

func (c *Credential) open(aead cipher.AEAD) ([]byte, error) {
	plain, err := aead.Open(nil, nil, c.sealed, c.associatedData())
	if err != nil || len(plain) == 0 {
		return nil, errDecrypt
	}
	return plain, nil
}

// Token is only for server-side Git operations after authorization and CheckURL.
func (s *Store) Token(c *Credential) (string, error) {
	if c == nil {
		return "", errDecrypt
	}
	aead, err := s.cipher(false)
	if err != nil {
		return "", err
	}
	token, err := c.open(aead)
	defer clear(token)
	return string(token), err
}
