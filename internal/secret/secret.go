// Package secret 提供用主密钥加密落库的能力。
//
// 为什么不用明文：GitHub token 和 LLM token 都是有全部仓库读写权限的凭据，
// 而 SQLite 文件会被备份、会被同步盘复制。加密后即便数据库文件泄露，
// 没有主密钥也解不开。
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
	"strings"
)

const prefix = "v1:"

// Box 是 AES-256-GCM 的加解密器。
type Box struct {
	aead cipher.AEAD
}

// New 用 32 字节密钥构造 Box。
func New(key []byte) (*Box, error) {
	if len(key) != 32 {
		return nil, fmt.Errorf("主密钥必须是 32 字节，当前 %d", len(key))
	}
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

// Seal 加密并返回带版本前缀的 base64 字符串。
func (b *Box) Seal(plain string) (string, error) {
	if plain == "" {
		return "", nil
	}
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	ct := b.aead.Seal(nonce, nonce, []byte(plain), nil)
	return prefix + base64.RawStdEncoding.EncodeToString(ct), nil
}

// Open 解密。空串原样返回；不带前缀的值视为历史明文（迁移期兼容）。
func (b *Box) Open(sealed string) (string, error) {
	if sealed == "" {
		return "", nil
	}
	if !strings.HasPrefix(sealed, prefix) {
		return sealed, nil
	}
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(sealed, prefix))
	if err != nil {
		return "", err
	}
	ns := b.aead.NonceSize()
	if len(raw) < ns {
		return "", errors.New("密文长度不足")
	}
	plain, err := b.aead.Open(nil, raw[:ns], raw[ns:], nil)
	if err != nil {
		return "", errors.New("解密失败：主密钥不匹配")
	}
	return string(plain), nil
}

// LoadOrCreateKey 读取主密钥；不存在则生成并落盘（0600）。
//
// 优先级：显式传入 > 环境变量 > 文件。个人单机部署下自动生成是友好的，
// 但同时把路径打印出来，让用户知道「这个文件丢了所有 token 就解不开」。
func LoadOrCreateKey(explicit string, path string) ([]byte, error) {
	if explicit != "" {
		return decodeKey(explicit)
	}
	if env := os.Getenv("OMNIREVIEW_MASTER_KEY"); env != "" {
		return decodeKey(env)
	}
	if b, err := os.ReadFile(path); err == nil {
		s := strings.TrimSpace(string(b))
		if s != "" {
			return decodeKey(s)
		}
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	enc := base64.StdEncoding.EncodeToString(key)
	if err := os.WriteFile(path, []byte(enc+"\n"), 0o600); err != nil {
		return nil, err
	}
	return key, nil
}

func decodeKey(s string) ([]byte, error) {
	if raw, err := base64.StdEncoding.DecodeString(s); err == nil && len(raw) == 32 {
		return raw, nil
	}
	if raw, err := base64.RawStdEncoding.DecodeString(s); err == nil && len(raw) == 32 {
		return raw, nil
	}
	if len(s) == 32 {
		return []byte(s), nil
	}
	return nil, errors.New("主密钥格式无效：需要 32 字节原文或 base64")
}
