package service

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/config"
)

// Refusal audit encryption keys are derived from totp.encryption_key using a
// dedicated HKDF domain so they remain isolated from TOTP secrets and
// input-moderation evidence.
const refusalAuditEncInfo = "saiai/refusal-audit/enc/v1"

var errRefusalAuditKeyUnknown = errors.New("refusal audit encryption key is not configured")

// UsageRefusalAuditAAD binds one encrypted refusal audit row to its usage log
// context. It is stored next to the ciphertext and re-encoded with this exact
// struct field order to rebuild GCM additional authenticated data.
type UsageRefusalAuditAAD struct {
	UsageLogID int64  `json:"usage_log_id"`
	UserID     int64  `json:"user_id"`
	APIKeyID   int64  `json:"api_key_id"`
	AccountID  int64  `json:"account_id"`
	StopReason string `json:"stop_reason"`
}

type usageRefusalAuditCrypto struct {
	keyID   string
	enc     []byte
	decrypt map[string][]byte
}

func deriveRefusalAuditKey(root string) (enc []byte, keyID string, err error) {
	secret, err := hex.DecodeString(strings.TrimSpace(root))
	if err != nil || len(secret) != 32 {
		return nil, "", fmt.Errorf("refusal audit root key must be 32 bytes hex")
	}
	if enc, err = hkdf.Key(sha256.New, secret, nil, refusalAuditEncInfo, 32); err != nil {
		return nil, "", err
	}
	sum := sha256.Sum256(enc)
	return enc, hex.EncodeToString(sum[:])[:16], nil
}

// newUsageRefusalAuditCrypto uses root for new refusal audit records; previous
// keys are retained strictly for decryption across key rotations.
func newUsageRefusalAuditCrypto(root string, previous []string) (*usageRefusalAuditCrypto, error) {
	enc, keyID, err := deriveRefusalAuditKey(root)
	if err != nil {
		return nil, err
	}
	c := &usageRefusalAuditCrypto{
		keyID:   keyID,
		enc:     enc,
		decrypt: map[string][]byte{keyID: enc},
	}
	for _, old := range previous {
		oldEnc, oldID, err := deriveRefusalAuditKey(old)
		if err != nil {
			return nil, fmt.Errorf("previous refusal audit key: %w", err)
		}
		if _, exists := c.decrypt[oldID]; !exists {
			c.decrypt[oldID] = oldEnc
		}
	}
	return c, nil
}

func refusalAuditCryptoFromConfig(cfg *config.Config) *usageRefusalAuditCrypto {
	if cfg == nil || !cfg.Totp.EncryptionKeyConfigured {
		return nil
	}
	c, err := newUsageRefusalAuditCrypto(cfg.Totp.EncryptionKey, cfg.Gateway.InputModeration.EvidencePreviousKeys)
	if err != nil {
		slog.Warn("usage_refusal_audit_key_invalid", "error", err)
		return nil
	}
	return c
}

func (c *usageRefusalAuditCrypto) KeyID() string { return c.keyID }

func refusalAuditAADBytes(aad UsageRefusalAuditAAD) []byte {
	b, _ := json.Marshal(aad)
	return b
}

func (c *usageRefusalAuditCrypto) Seal(aad UsageRefusalAuditAAD, plaintext []byte) (string, error) {
	gcm, err := refusalAuditGCM(c.enc)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", fmt.Errorf("generate nonce: %w", err)
	}
	return base64.StdEncoding.EncodeToString(gcm.Seal(nonce, nonce, plaintext, refusalAuditAADBytes(aad))), nil
}

func (c *usageRefusalAuditCrypto) Open(keyID string, aad UsageRefusalAuditAAD, ciphertext string) ([]byte, error) {
	key, ok := c.decrypt[keyID]
	if !ok {
		return nil, errRefusalAuditKeyUnknown
	}
	raw, err := base64.StdEncoding.DecodeString(ciphertext)
	if err != nil {
		return nil, fmt.Errorf("decode refusal audit ciphertext: %w", err)
	}
	gcm, err := refusalAuditGCM(key)
	if err != nil {
		return nil, err
	}
	if len(raw) < gcm.NonceSize() {
		return nil, fmt.Errorf("refusal audit ciphertext too short")
	}
	plaintext, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], refusalAuditAADBytes(aad))
	if err != nil {
		return nil, fmt.Errorf("refusal audit authentication failed")
	}
	return plaintext, nil
}

func refusalAuditGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create cipher: %w", err)
	}
	return cipher.NewGCM(block)
}
