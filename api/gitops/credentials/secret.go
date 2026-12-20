package credentials

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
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
	var info os.FileInfo
	var err error
	if path == "" {
		if s.conn.GetStorePath() == "" {
			return nil, errKey
		}
		path = filepath.Join(s.conn.GetStorePath(), keyFileName)
		info, err = os.Lstat(path)
		if empty && errors.Is(err, os.ErrNotExist) {
			if err := createKey(path); err != nil {
				return nil, errKey
			}
			info, err = os.Lstat(path)
		}
		if err != nil || !info.Mode().IsRegular() || info.Size() != keySize || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
			return nil, errKey
		}
	} else {
		// External keys may be symlinked (e.g. Kubernetes Secret mounts),
		// but must still resolve to a regular, exact-size, non-world-accessible file.
		info, err = os.Stat(path)
		if err != nil || !info.Mode().IsRegular() || info.Size() != keySize || (runtime.GOOS != "windows" && info.Mode().Perm()&0007 != 0) {
			return nil, errKey
		}
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, errKey
	}
	defer f.Close()
	finfo, err := f.Stat()
	if err != nil || !os.SameFile(info, finfo) || !finfo.Mode().IsRegular() || finfo.Size() != keySize {
		return nil, errKey
	}
	key, err := io.ReadAll(io.LimitReader(f, keySize+1))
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
