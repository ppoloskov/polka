package server

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// loadSecretKey loads or creates a per-installation 32-byte AES-256 key under
// dataDir/secret.key (0600). When dataDir is empty (unit tests), it generates
// an ephemeral in-memory key without touching disk.
func loadSecretKey(dataDir string) ([]byte, error) {
	key := make([]byte, 32)
	if dataDir == "" {
		if _, err := rand.Read(key); err != nil {
			return nil, fmt.Errorf("generate ephemeral secret key: %w", err)
		}
		return key, nil
	}
	path := filepath.Join(dataDir, "secret.key")
	if b, err := os.ReadFile(path); err == nil {
		if len(b) == 32 {
			return b, nil
		}
		return nil, fmt.Errorf("invalid secret.key length %d (want 32)", len(b))
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read secret.key: %w", err)
	}
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("generate secret key: %w", err)
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, key, 0o600); err != nil {
		return nil, fmt.Errorf("write secret.key: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return nil, fmt.Errorf("commit secret.key: %w", err)
	}
	return key, nil
}

func (s *Server) sealBytes(plain []byte) (string, error) {
	if len(s.secret) != 32 {
		return "", errors.New("secret key not initialized")
	}
	block, err := aes.NewCipher(s.secret)
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(gcm.Seal(nonce, nonce, plain, nil)), nil
}

func (s *Server) openBytes(enc string) ([]byte, error) {
	if len(s.secret) != 32 {
		return nil, errors.New("secret key not initialized")
	}
	raw, err := base64.RawURLEncoding.DecodeString(enc)
	if err != nil {
		raw, err = base64.StdEncoding.DecodeString(enc)
		if err != nil {
			return nil, err
		}
	}
	block, err := aes.NewCipher(s.secret)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil || len(raw) < gcm.NonceSize() {
		return nil, errors.New("invalid ciphertext")
	}
	nonce, ct := raw[:gcm.NonceSize()], raw[gcm.NonceSize():]
	return gcm.Open(nil, nonce, ct, nil)
}

// encryptSecret returns base64(nonce||ciphertext); "" stays "".
func (s *Server) encryptSecret(plain string) string {
	if plain == "" {
		return ""
	}
	out, err := s.sealBytes([]byte(plain))
	if err != nil {
		s.log.Error("encrypt secret", "error", err)
		return ""
	}
	return out
}

func (s *Server) decryptSecret(enc string) string {
	if enc == "" {
		return ""
	}
	plain, err := s.openBytes(enc)
	if err != nil {
		s.log.Warn("decrypt secret failed", "error", err)
		return ""
	}
	return string(plain)
}
