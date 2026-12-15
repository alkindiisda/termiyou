package store

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"golang.org/x/crypto/scrypt"
)

const encFormat = "termiyou-encrypted-v1"

type envelope struct {
	Format string `json:"format"`
	KDF    string `json:"kdf"`
	Salt   []byte `json:"salt"`
	Nonce  []byte `json:"nonce"`
	Data   []byte `json:"data"`
}

// cipherState caches the derived key so scrypt only runs once per salt.
type cipherState struct {
	mu         sync.Mutex
	passphrase string
	salt       []byte
	key        []byte
}

func isEncrypted(data []byte) bool {
	var e struct {
		Format string `json:"format"`
	}
	return json.Unmarshal(data, &e) == nil && e.Format == encFormat
}

func deriveKey(pass string, salt []byte) ([]byte, error) {
	return scrypt.Key([]byte(pass), salt, 1<<15, 8, 1, 32)
}

func (c *cipherState) aead() (cipher.AEAD, error) {
	block, err := aes.NewCipher(c.key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func (c *cipherState) encrypt(plain []byte) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.key == nil {
		c.salt = make([]byte, 16)
		if _, err := rand.Read(c.salt); err != nil {
			return nil, err
		}
		k, err := deriveKey(c.passphrase, c.salt)
		if err != nil {
			return nil, err
		}
		c.key = k
	}
	gcm, err := c.aead()
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	env := envelope{
		Format: encFormat,
		KDF:    "scrypt-n32768-r8-p1/aes-256-gcm",
		Salt:   c.salt,
		Nonce:  nonce,
		Data:   gcm.Seal(nil, nonce, plain, []byte(encFormat)),
	}
	return json.MarshalIndent(env, "", "  ")
}

func (c *cipherState) decrypt(data []byte) ([]byte, error) {
	var env envelope
	if err := json.Unmarshal(data, &env); err != nil {
		return nil, err
	}
	if len(env.Salt) == 0 {
		return nil, errors.New("encrypted vault: missing salt")
	}
	key, err := deriveKey(c.passphrase, env.Salt)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	c.salt, c.key = env.Salt, key
	gcm, err := c.aead()
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	plain, err := gcm.Open(nil, env.Nonce, env.Data, []byte(encFormat))
	if err != nil {
		return nil, fmt.Errorf("decrypt vault: wrong encryption key or corrupted data")
	}
	return plain, nil
}
