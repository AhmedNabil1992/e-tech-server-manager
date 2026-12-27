package node

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"servergate/internal/store"
)

// The saved SMTP password goes only to the server it was entered for.
func TestSMTPPasswordStaysWithItsHost(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	s := &Node{st: st}
	put := func(body string) int {
		rec := httptest.NewRecorder()
		s.putAlertSettings(rec, httptest.NewRequest(http.MethodPut, "/alerts/settings", strings.NewReader(body)))
		return rec.Code
	}
	if c := put(`{"smtpHost":"smtp.example.com","smtpUser":"u","smtpPass":"p"}`); c != http.StatusOK {
		t.Fatalf("saving: %d", c)
	}
	if c := put(`{"smtpHost":"SMTP.example.com","smtpUser":"u"}`); c != http.StatusOK || st.Snapshot().Alerts.SMTPPass != "p" {
		t.Fatalf("same host keeps the password: %d", c)
	}
	if c := put(`{"smtpHost":"evil.example.net","smtpUser":"u"}`); c != http.StatusBadRequest || st.Snapshot().Alerts.SMTPPass != "p" {
		t.Fatalf("another host: %d", c)
	}
}
