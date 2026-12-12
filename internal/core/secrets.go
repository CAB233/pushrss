package core

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"
	"unicode/utf8"
)

const (
	secretVersion   = "v1"
	secretAADPrefix = "pushrss:v1:"
	secretKeyBytes  = 32
	secretIVBytes   = 12
)

// SecretStore encrypts and decrypts channel credentials bound to a context (channel ID).
type SecretStore interface {
	Encrypt(plaintext, context string) (string, error)
	Decrypt(envelope, context string) (string, error)
}

// AESGCMStore implements SecretStore using AES-256-GCM compatible with
// packages/core/secrets.ts:
//
//	v1.<stdBase64(12B iv)>.<stdBase64(ciphertext||16B tag)>
//	AAD = "pushrss:v1:" + context
type AESGCMStore struct {
	gcm cipher.AEAD
}

// NewSecretStore initializes an AESGCMStore from a 32-byte standard Base64 master key.
func NewSecretStore(masterKey string) (*AESGCMStore, error) {
	raw, err := decodeStrictStdBase64(masterKey)
	if err != nil || len(raw) != secretKeyBytes {
		return nil, errors.New("PUSHRSS_MASTER_KEY 必须为 32 字节随机密钥的 Base64 编码")
	}
	defer zeroBytes(raw)

	block, err := aes.NewCipher(raw)
	if err != nil {
		return nil, errors.New("PUSHRSS_MASTER_KEY 必须为 32 字节随机密钥的 Base64 编码")
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, errors.New("PUSHRSS_MASTER_KEY 必须为 32 字节随机密钥的 Base64 编码")
	}
	return &AESGCMStore{gcm: gcm}, nil
}

// Encrypt encrypts plaintext with a fresh 12-byte random IV and AAD bound to context.
func (s *AESGCMStore) Encrypt(plaintext, context string) (string, error) {
	iv := make([]byte, secretIVBytes)
	if _, err := rand.Read(iv); err != nil {
		return "", err
	}
	aad := []byte(secretAADPrefix + context)
	sealed := s.gcm.Seal(nil, iv, []byte(plaintext), aad)
	return secretVersion + "." +
		base64.StdEncoding.EncodeToString(iv) + "." +
		base64.StdEncoding.EncodeToString(sealed), nil
}

// Decrypt authenticates and decrypts an envelope bound to context.
func (s *AESGCMStore) Decrypt(envelope, context string) (string, error) {
	const decryptErr = "渠道凭据解密失败，请检查主密钥、渠道标识和密文完整性"
	parts := strings.Split(envelope, ".")
	if len(parts) != 3 || parts[0] != secretVersion {
		return "", errors.New(decryptErr)
	}
	iv, err := decodeStrictStdBase64(parts[1])
	if err != nil || len(iv) != secretIVBytes {
		return "", errors.New(decryptErr)
	}
	ciphertext, err := decodeStrictStdBase64(parts[2])
	if err != nil {
		return "", errors.New(decryptErr)
	}
	aad := []byte(secretAADPrefix + context)
	plaintext, err := s.gcm.Open(nil, iv, ciphertext, aad)
	if err != nil || !utf8.Valid(plaintext) {
		return "", errors.New(decryptErr)
	}
	return string(plaintext), nil
}

func decodeStrictStdBase64(value string) ([]byte, error) {
	if value == "" {
		return nil, errors.New("编码无效")
	}
	// Reject whitespace or non-canonical padding/bits identically to TS decode().
	if strings.ContainsAny(value, " \t\r\n") {
		return nil, errors.New("编码无效")
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(value)
	if err != nil {
		return nil, errors.New("编码无效")
	}
	if base64.StdEncoding.EncodeToString(raw) != value {
		return nil, errors.New("编码无效")
	}
	return raw, nil
}

func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}
