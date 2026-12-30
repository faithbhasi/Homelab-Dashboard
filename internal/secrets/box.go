package secrets

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
)

// Box seals and opens stored credentials. The master key lives in a file outside
// the database, so a stolen database or backup is useless on its own.
type Box struct{ aead cipher.AEAD }

// OpenBox loads the master key from $UPDMON_MASTER_KEY_FILE, or <dataDir>/master.key.
// If the file does not exist it creates one (mode 0600) and reports created=true.
func OpenBox(dataDir string) (b *Box, created bool, err error) {
	path := os.Getenv("UPDMON_MASTER_KEY_FILE")
	if path == "" {
		path = filepath.Join(dataDir, "master.key")
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, false, err
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			return nil, false, err
		}
		if err := os.WriteFile(path, []byte(hex.EncodeToString(key)+"\n"), 0o600); err != nil {
			return nil, false, err
		}
		b, err := newBox(key)
		return b, true, err
	}
	if err != nil {
		return nil, false, err
	}
	if fi, serr := os.Stat(path); serr == nil && fi.Mode().Perm()&0o077 != 0 {
		log.Printf("warning: %s can be read by other users on this machine (mode %o). Run: chmod 600 %s", path, fi.Mode().Perm(), path)
	}
	key, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(key) != 32 {
		return nil, false, fmt.Errorf("master key file %s must contain 64 hex characters", path)
	}
	b, err = newBox(key)
	return b, false, err
}

func newBox(key []byte) (*Box, error) {
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	g, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	return &Box{aead: g}, nil
}

// Seal encrypts plain. aad binds the ciphertext to its purpose (for example
// "target:3"), so a sealed value cannot be moved to another row.
func (b *Box) Seal(plain []byte, aad string) string {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		panic(err)
	}
	return base64.StdEncoding.EncodeToString(b.aead.Seal(nonce, nonce, plain, []byte(aad)))
}

// signMark comes before the signature at the end of a file. SQLite ignores what follows the last page.
const signMark = "\nLIGHTHOUSE-SIGNED "

// Sign adds a signature to the end of a file, which only this master key can make.
func (b *Box) Sign(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, err = io.Copy(h, f) // leaves the position at the end
	if err == nil {
		_, err = f.WriteString(signMark + b.Seal(h.Sum(nil), "file"))
	}
	return errors.Join(err, f.Close())
}

// Unsign takes the signature off a file and reports whether the file is still what was signed.
func (b *Box) Unsign(path string) (ok bool, err error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return false, err
	}
	defer f.Close()
	size, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return false, err
	}
	end := make([]byte, len(signMark)+base64.StdEncoding.EncodedLen(b.aead.NonceSize()+sha256.Size+b.aead.Overhead()))
	at := size - int64(len(end))
	if at < 0 {
		return false, nil
	}
	if _, err := f.ReadAt(end, at); err != nil {
		return false, err
	}
	sealed, found := strings.CutPrefix(string(end), signMark)
	if !found {
		return false, nil
	}
	if err := f.Truncate(at); err != nil {
		return false, err
	}
	want, err := b.Open(sealed, "file")
	if err != nil {
		return false, nil
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return false, err
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return false, err
	}
	return bytes.Equal(h.Sum(nil), want), nil
}

func (b *Box) Open(sealed, aad string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil || len(raw) < b.aead.NonceSize() {
		return nil, errors.New("sealed value is malformed")
	}
	n := b.aead.NonceSize()
	plain, err := b.aead.Open(nil, raw[:n], raw[n:], []byte(aad))
	if err != nil {
		return nil, errors.New("cannot decrypt: wrong master key or tampered value")
	}
	return plain, nil
}
