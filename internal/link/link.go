// Package link holds what the core and its agents share to trust each other: the
// link token, self-signed certificates with pinned fingerprints, and the pairing MAC.
//
// The core dials the agent over mutual TLS. Each side pins the other's certificate:
//   - the agent learns the core's fingerprint from the token it was installed with;
//   - the core learns the agent's fingerprint when pairing, and accepts it only when
//     the agent proves it knows the token's secret for exactly that certificate.
package link

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"strings"
	"time"

	"servergate/internal/store"
)

const tokenPrefix = "sga1."

// Token is what the core hands to an agent at install time.
type Token struct {
	Secret []byte // pairing secret, 32 bytes
	CoreFP string // SHA-256 of the core's client certificate, hex
}

type tokenJSON struct {
	S string `json:"s"`
	C string `json:"c"`
}

func (t Token) String() string {
	b, _ := json.Marshal(tokenJSON{S: base64.RawURLEncoding.EncodeToString(t.Secret), C: t.CoreFP})
	return tokenPrefix + base64.RawURLEncoding.EncodeToString(b)
}

// ParseToken reads a token made by Token.String.
func ParseToken(s string) (Token, error) {
	bad := errors.New("this is not a server-gate agent token (it starts with " + tokenPrefix + ")")
	s = strings.TrimSpace(s)
	if !strings.HasPrefix(s, tokenPrefix) {
		return Token{}, bad
	}
	raw, err := base64.RawURLEncoding.DecodeString(s[len(tokenPrefix):])
	if err != nil {
		return Token{}, bad
	}
	var tj tokenJSON
	if err := json.Unmarshal(raw, &tj); err != nil {
		return Token{}, bad
	}
	sec, err := base64.RawURLEncoding.DecodeString(tj.S)
	if err != nil || len(sec) != 32 {
		return Token{}, errors.New("the token's secret is damaged: copy the whole token again")
	}
	if fp, err := hex.DecodeString(tj.C); err != nil || len(fp) != sha256.Size {
		return Token{}, errors.New("the token's core fingerprint is damaged: copy the whole token again")
	}
	return Token{Secret: sec, CoreFP: strings.ToLower(tj.C)}, nil
}

// NewSecret returns 32 random bytes.
func NewSecret() []byte {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return b
}

// NewKeyPair makes a self-signed ECDSA P-256 certificate valid for 20 years, usable
// as both a TLS server and client certificate. Trust comes from pinning, not a CA.
func NewKeyPair(commonName string) (store.KeyPair, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return store.KeyPair{}, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return store.KeyPair{}, err
	}
	now := time.Now()
	tpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: commonName},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.AddDate(20, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth, x509.ExtKeyUsageClientAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return store.KeyPair{}, err
	}
	kd, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return store.KeyPair{}, err
	}
	return store.KeyPair{
		Cert: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})),
		Key:  string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kd})),
	}, nil
}

// Load turns a stored key pair into a TLS certificate and its fingerprint.
func Load(kp store.KeyPair) (tls.Certificate, string, error) {
	c, err := tls.X509KeyPair([]byte(kp.Cert), []byte(kp.Key))
	if err != nil {
		return tls.Certificate{}, "", err
	}
	return c, Fingerprint(c.Certificate[0]), nil
}

// Fingerprint is the hex SHA-256 of a DER certificate.
func Fingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}

// SameFP compares two hex fingerprints in constant time.
func SameFP(a, b string) bool {
	return len(a) == len(b) && subtle.ConstantTimeCompare([]byte(strings.ToLower(a)), []byte(strings.ToLower(b))) == 1
}

// PairMAC is the agent's proof that it knows the secret, bound to the certificate the
// core sees in the TLS handshake, so a man in the middle cannot reuse it.
func PairMAC(secret []byte, agentFP, nonce string) string {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte("mg-server-gate pair v1\x00"))
	m.Write([]byte(strings.ToLower(agentFP)))
	m.Write([]byte{0})
	m.Write([]byte(nonce))
	return hex.EncodeToString(m.Sum(nil))
}

// CheckMAC verifies a PairMAC in constant time.
func CheckMAC(secret []byte, agentFP, nonce, mac string) bool {
	want := PairMAC(secret, agentFP, nonce)
	return len(mac) == len(want) && hmac.Equal([]byte(want), []byte(strings.ToLower(mac)))
}

// PinPeer returns a VerifyPeerCertificate func that accepts only the certificate
// whose fingerprint fp() returns. With fp() == "" it accepts any certificate and
// reports what it saw through seen (used while pairing).
func PinPeer(fp func() string, seen func(string)) func([][]byte, [][]*x509.Certificate) error {
	return func(raw [][]byte, _ [][]*x509.Certificate) error {
		if len(raw) == 0 {
			return errors.New("peer sent no certificate")
		}
		got := Fingerprint(raw[0])
		if seen != nil {
			seen(got)
		}
		want := fp()
		if want == "" {
			return nil
		}
		if !SameFP(got, want) {
			return errors.New("peer certificate does not match the pinned fingerprint")
		}
		return nil
	}
}
