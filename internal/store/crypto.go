package store

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
)

const encryptedPrefix = "enc:v1:"

func (s *Store) EncryptSecret(plain string) (string, error) {
	return encrypt(s.key, plain)
}

func (s *Store) DecryptSecret(encrypted string) (string, error) {
	return decrypt(s.key, encrypted)
}

func localCipher(dir string) (cipher.AEAD, error) {
	key, err := masterKey(filepath.Join(dir, ".master.key"))
	if err != nil {
		return nil, err
	}
	host, err := os.Hostname()
	if err != nil {
		return nil, err
	}
	current, err := user.Current()
	if err != nil {
		return nil, err
	}
	identity := strings.Join([]string{host, current.Username, runtime.GOOS, runtime.GOARCH}, "\x00")
	digest := sha256.Sum256(append(key, identity...))
	block, err := aes.NewCipher(digest[:])
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func masterKey(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
		// Publish the complete key without replacing one installed by another process.
		err = writeAtomic(path, func(file *os.File) error {
			_, err := file.Write(key)
			return err
		}, os.Link)
		if err != nil && !errors.Is(err, os.ErrExist) {
			return nil, err
		}
		data, err = os.ReadFile(path)
	}
	if err != nil {
		return nil, err
	}
	if len(data) != 32 {
		return nil, errors.New("invalid QingDB master key length")
	}
	if err := os.Chmod(path, 0600); err != nil {
		return nil, err
	}
	return data, nil
}

func encrypt(aead cipher.AEAD, value string) (string, error) {
	if value == "" {
		return "", nil
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	encrypted := aead.Seal(nonce, nonce, []byte(value), nil)
	return encryptedPrefix + base64.StdEncoding.EncodeToString(encrypted), nil
}

func decrypt(aead cipher.AEAD, value string) (string, error) {
	if value == "" {
		return "", nil
	}
	encoded, ok := strings.CutPrefix(value, encryptedPrefix)
	if !ok {
		return "", errors.New("unsupported credential format")
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(data) < aead.NonceSize()+aead.Overhead() {
		return "", errors.New("invalid encrypted credential")
	}
	nonce, ciphertext := data[:aead.NonceSize()], data[aead.NonceSize():]
	plain, err := aead.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return "", fmt.Errorf("decrypt credential: %w", err)
	}
	return string(plain), nil
}
