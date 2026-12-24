package link

import (
	"strings"
	"testing"
)

func TestTokenRoundTrip(t *testing.T) {
	kp, err := NewKeyPair("t")
	if err != nil {
		t.Fatal(err)
	}
	_, fp, err := Load(kp)
	if err != nil {
		t.Fatal(err)
	}
	tok := Token{Secret: NewSecret(), CoreFP: fp}
	s := tok.String()
	if !strings.HasPrefix(s, "sga1.") {
		t.Fatalf("prefix: %s", s)
	}
	got, err := ParseToken("  " + s + "\n")
	if err != nil {
		t.Fatal(err)
	}
	if string(got.Secret) != string(tok.Secret) || got.CoreFP != fp {
		t.Fatal("round trip changed the token")
	}
	for _, bad := range []string{"", "sga1.", "sga1.!!!", "xyz." + s[5:], s[:len(s)-8]} {
		if _, err := ParseToken(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestPairMACBindsCertificate(t *testing.T) {
	sec := NewSecret()
	mac := PairMAC(sec, "aa", "nonce-1234567890")
	if !CheckMAC(sec, "aa", "nonce-1234567890", mac) {
		t.Fatal("valid mac rejected")
	}
	if CheckMAC(sec, "bb", "nonce-1234567890", mac) {
		t.Fatal("mac accepted for another certificate")
	}
	if CheckMAC(sec, "aa", "nonce-other-12345", mac) {
		t.Fatal("mac accepted for another nonce")
	}
	if CheckMAC(NewSecret(), "aa", "nonce-1234567890", mac) {
		t.Fatal("mac accepted with another secret")
	}
}
