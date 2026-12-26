package server

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"golang.org/x/crypto/argon2"
)

// A downloaded backup is always encrypted: it holds every secret the gate has (the
// core's private key, which every agent trusts, deploy keys, tokens, the SMTP
// password, secret variables). The key comes from a passphrase through Argon2id and
// seals the backup with AES-256-GCM. The envelope keeps a summary in the clear, for
// the restore dialog; it is bound into the seal, so it cannot be changed unnoticed.
const (
	encryptedKind = "mg-server-gate-backup-encrypted"
	minPassphrase = 12

	// Argon2id at OWASP's recommended minimum (19 MiB, 2 passes): the gate runs with a
	// 128 MB memory limit. Files are read with at most the limits below, so a crafted
	// file cannot make a restore use more.
	kdfTime, kdfMemoryKiB, kdfThreads = 2, 19 * 1024, 1
	maxKDFTime, maxKDFMemoryKiB       = 10, 64 * 1024
)

type backupSummary struct {
	Servers int `json:"servers"`
	Apps    int `json:"apps"`
	Domains int `json:"domains"`
}

type backupKDF struct {
	Name      string `json:"name"` // argon2id
	Time      uint32 `json:"time"`
	MemoryKiB uint32 `json:"memoryKiB"`
	Threads   uint8  `json:"threads"`
	Salt      []byte `json:"salt"`
}

// envelopeHeader is everything of the envelope except the sealed data: the additional
// data of the seal.
type envelopeHeader struct {
	Kind    string        `json:"kind"`
	Format  int           `json:"format"`
	Created time.Time     `json:"created"`
	Version string        `json:"version"`
	Summary backupSummary `json:"summary"`
	KDF     backupKDF     `json:"kdf"`
	Cipher  string        `json:"cipher"` // aes-256-gcm
	Nonce   []byte        `json:"nonce"`
}

type backupEnvelope struct {
	envelopeHeader
	Data []byte `json:"data"`
}

func summarize(b *backupFile) backupSummary {
	s := backupSummary{Servers: len(b.Core.Servers), Apps: len(b.Core.Apps)}
	for _, nb := range b.Servers {
		s.Domains += len(nb.Domains)
	}
	return s
}

func backupKey(pass string, k backupKDF) []byte {
	return argon2.IDKey([]byte(pass), k.Salt, k.Time, k.MemoryKiB, k.Threads, 32)
}

func gcm(key []byte) (cipher.AEAD, error) {
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(blk)
}

// sealBackup encrypts a backup with a passphrase.
func sealBackup(b *backupFile, pass string) (*backupEnvelope, error) {
	if len([]rune(pass)) < minPassphrase {
		return nil, fmt.Errorf("the passphrase must be at least %d characters", minPassphrase)
	}
	plain, err := json.Marshal(b)
	if err != nil {
		return nil, err
	}
	env := &backupEnvelope{envelopeHeader: envelopeHeader{Kind: encryptedKind, Format: backupFormat,
		Created: b.Created, Version: b.Version, Summary: summarize(b), Cipher: "aes-256-gcm",
		KDF: backupKDF{Name: "argon2id", Time: kdfTime, MemoryKiB: kdfMemoryKiB, Threads: kdfThreads, Salt: make([]byte, 16)}}}
	if _, err := rand.Read(env.KDF.Salt); err != nil {
		return nil, err
	}
	aead, err := gcm(backupKey(pass, env.KDF))
	if err != nil {
		return nil, err
	}
	env.Nonce = make([]byte, aead.NonceSize())
	if _, err := rand.Read(env.Nonce); err != nil {
		return nil, err
	}
	ad, err := json.Marshal(env.envelopeHeader)
	if err != nil {
		return nil, err
	}
	env.Data = aead.Seal(nil, env.Nonce, plain, ad)
	return env, nil
}

var errBadPassphrase = errors.New("the passphrase is wrong, or the file was changed")

// openBackup decrypts an envelope, returning the backup's JSON.
func openBackup(raw []byte, pass string) ([]byte, error) {
	var env backupEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, errors.New("the file is not valid JSON")
	}
	k := env.KDF
	if env.Format < 1 || env.Format > backupFormat {
		return nil, fmt.Errorf("this backup has format %d; this gate reads format %d or older: update the gate first", env.Format, backupFormat)
	}
	if env.Cipher != "aes-256-gcm" || k.Name != "argon2id" || len(k.Salt) < 16 || k.Time < 1 || k.Time > maxKDFTime ||
		k.MemoryKiB < 8*1024 || k.MemoryKiB > maxKDFMemoryKiB || k.Threads < 1 || k.Threads > 4 {
		return nil, errors.New("this encrypted backup uses settings this gate does not read")
	}
	if pass == "" {
		return nil, errors.New("this backup is encrypted: enter its passphrase")
	}
	aead, err := gcm(backupKey(pass, k))
	if err != nil {
		return nil, err
	}
	if len(env.Nonce) != aead.NonceSize() {
		return nil, errors.New("the encrypted backup is damaged")
	}
	ad, err := json.Marshal(env.envelopeHeader)
	if err != nil {
		return nil, err
	}
	plain, err := aead.Open(nil, env.Nonce, env.Data, ad)
	if err != nil {
		return nil, errBadPassphrase
	}
	return plain, nil
}
