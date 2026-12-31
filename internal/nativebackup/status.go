// Package nativebackup provides a local, opt-in MySQL/MariaDB backup runner and
// a small status-only interface for the unprivileged monitoring agent.
package nativebackup

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const MaxStatusBytes = 4096

var snapshotID = regexp.MustCompile(`^[a-f0-9]{8,64}$`)

type Status struct {
	Version     int       `json:"version"`
	LastAttempt time.Time `json:"lastAttempt"`
	LastSuccess time.Time `json:"lastSuccess,omitempty"`
	Outcome     string    `json:"outcome"` // running, success, failed
	SnapshotID  string    `json:"snapshotId,omitempty"`
	Bytes       uint64    `json:"bytes,omitempty"`
}

// View deliberately excludes snapshot IDs, credentials, file paths and SQL.
type View struct {
	State         string    `json:"state"`
	LastAttempt   time.Time `json:"lastAttempt,omitempty"`
	LastSuccess   time.Time `json:"lastSuccess,omitempty"`
	Bytes         uint64    `json:"bytes,omitempty"`
	MaxAgeSeconds int64     `json:"maxAgeSeconds"`
}

func ValidPath(path string) bool {
	return filepath.IsAbs(path) && filepath.Clean(path) == path && path != "/" && len(path) <= 4096 &&
		!strings.ContainsAny(path, "\x00\r\n\t")
}

// ReadStatus reads only a bounded regular file, rejecting final-component
// symlinks and FIFOs on Linux. The configured parent must be trusted/local.
func ReadStatus(path string) (Status, error) {
	var s Status
	if !ValidPath(path) {
		return s, errors.New("invalid backup status path")
	}
	f, err := openStatus(path)
	if err != nil {
		return s, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > MaxStatusBytes {
		return s, errors.New("invalid backup status file")
	}
	b, err := io.ReadAll(io.LimitReader(f, MaxStatusBytes+1))
	if err != nil || len(b) > MaxStatusBytes {
		return s, errors.New("invalid backup status size")
	}
	if err = json.Unmarshal(b, &s); err != nil {
		return Status{}, errors.New("invalid backup status")
	}
	if s.Version != 1 || s.LastAttempt.IsZero() || s.LastSuccess.After(s.LastAttempt) && s.Outcome != "success" ||
		(s.Outcome != "running" && s.Outcome != "success" && s.Outcome != "failed") ||
		(!s.LastSuccess.IsZero() && !snapshotID.MatchString(s.SnapshotID)) ||
		(s.LastSuccess.IsZero() && (s.SnapshotID != "" || s.Bytes != 0)) ||
		(s.Outcome == "success" && (s.LastSuccess.IsZero() || s.LastSuccess.Before(s.LastAttempt) || s.Bytes == 0)) {
		return Status{}, errors.New("invalid backup status fields")
	}
	return s, nil
}

func ReadView(path string, maxAge time.Duration, now time.Time) View {
	v := View{State: "unavailable", MaxAgeSeconds: int64(maxAge.Seconds())}
	s, err := ReadStatus(path)
	if err != nil {
		if os.IsNotExist(err) {
			v.State = "missing"
		}
		return v
	}
	// Small time drift is tolerated; clearly future timestamps must not suppress alerts.
	if s.LastAttempt.After(now.Add(5*time.Minute)) || s.LastSuccess.After(now.Add(5*time.Minute)) {
		return v
	}
	v.LastAttempt, v.LastSuccess, v.Bytes = s.LastAttempt, s.LastSuccess, s.Bytes
	switch {
	case s.Outcome == "failed":
		v.State = "failed"
	case s.LastSuccess.IsZero():
		if s.Outcome == "running" && now.Sub(s.LastAttempt) < 6*time.Hour {
			v.State = "first-backup-running"
		} else {
			v.State = "missing"
		}
	case now.Sub(s.LastSuccess) > maxAge:
		v.State = "overdue"
	case s.Outcome == "running":
		if now.Sub(s.LastAttempt) > 6*time.Hour {
			v.State = "overdue"
		} else {
			v.State = "running"
		}
	default:
		v.State = "healthy"
	}
	return v
}

// WriteStatus atomically replaces only the status record, never any dump.
func WriteStatus(path string, s Status) error {
	if !ValidPath(path) {
		return errors.New("invalid backup status path")
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".status-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(0640); err != nil {
		f.Close()
		return err
	}
	if err = json.NewEncoder(f).Encode(s); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	d, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
