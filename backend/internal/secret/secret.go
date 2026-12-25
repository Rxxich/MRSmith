// Package secret encrypts small secrets (tokens, keys) before they go into
// the database. The key lives in a file next to the database and never
// goes into backups: secrets go there locked with the admin's password.
package secret

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/crypto/argon2"

	"mrsmith/internal/apperr"
)

const keySize = 32

type Box struct{ aead cipher.AEAD }

// Open loads the key from dir/secret.key, creating it on first use.
func Open(dir string) (*Box, error) {
	path := filepath.Join(dir, "secret.key")
	key, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		key = make([]byte, keySize)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
		if err := os.WriteFile(path, key, 0o600); err != nil {
			return nil, fmt.Errorf("ключ шифрования %s: %w", path, err)
		}
	} else if err != nil {
		return nil, fmt.Errorf("ключ шифрования %s: %w", path, err)
	}
	if len(key) != keySize {
		return nil, fmt.Errorf("ключ шифрования %s повреждён", path)
	}
	return New(key)
}

// PasswordKey makes a key for New out of a password. Its parameters are part
// of the format of backups: never change them.
func PasswordKey(password string, salt []byte) []byte {
	return argon2.IDKey([]byte(password), salt, 3, 64*1024, 1, keySize)
}

func New(key []byte) (*Box, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &Box{aead: aead}, nil
}

// Seal encrypts plain; label binds the result to its place (a record key),
// so a sealed value cannot be moved to another record.
func (b *Box) Seal(plain []byte, label string) string {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		panic(err)
	}
	return base64.RawStdEncoding.EncodeToString(b.aead.Seal(nonce, nonce, plain, []byte(label)))
}

// ErrCorrupt says so to the user: with another secret.key nothing else will.
var ErrCorrupt error = apperr.Conflict("секрет не расшифровывается: ключ secret.key заменён или запись повреждена")

func (b *Box) Open(sealed, label string) ([]byte, error) {
	raw, err := base64.RawStdEncoding.DecodeString(sealed)
	n := b.aead.NonceSize()
	if err != nil || len(raw) < n {
		return nil, ErrCorrupt
	}
	plain, err := b.aead.Open(nil, raw[:n], raw[n:], []byte(label))
	if err != nil {
		return nil, ErrCorrupt
	}
	return plain, nil
}
