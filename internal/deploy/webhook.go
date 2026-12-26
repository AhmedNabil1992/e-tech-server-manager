package deploy

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// Push is the part of a push event the gate needs.
type Push struct {
	Ref     string // refs/heads/<branch>
	After   string // the new tip
	Deleted bool
	Pusher  string
	Message string // the head commit's first line
}

// VerifyWebhook checks a webhook request against the app's secret. It accepts the
// HMAC-SHA256 signature GitHub, Gitea and Forgejo send (X-Hub-Signature-256,
// X-Gitea-Signature, X-Gogs-Signature) and GitLab's secret token (X-Gitlab-Token).
func VerifyWebhook(secret string, h http.Header, body []byte) error {
	if secret == "" {
		return errors.New("this app has no webhook secret")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	want := mac.Sum(nil)
	for _, name := range []string{"X-Hub-Signature-256", "X-Gitea-Signature", "X-Gogs-Signature"} {
		v := strings.TrimSpace(h.Get(name))
		if v == "" {
			continue
		}
		got, err := hex.DecodeString(strings.TrimPrefix(v, "sha256="))
		if err == nil && hmac.Equal(got, want) {
			return nil
		}
		return errors.New("the signature does not match: the webhook's secret is not this app's secret")
	}
	if v := h.Get("X-Gitlab-Token"); v != "" {
		if subtle.ConstantTimeCompare([]byte(v), []byte(secret)) == 1 {
			return nil
		}
		return errors.New("the secret token does not match this app's secret")
	}
	return errors.New("the request is not signed: set the webhook's secret to this app's secret, with content type application/json")
}

// ParsePush reads a push event. ignore is set (and push nil) for any other event.
func ParsePush(h http.Header, body []byte) (push *Push, ignore string, err error) {
	ev := strings.ToLower(h.Get("X-GitHub-Event") + h.Get("X-Gitea-Event") + h.Get("X-Gogs-Event") + h.Get("X-Gitlab-Event"))
	switch ev {
	case "", "push", "push hook":
	case "ping":
		return nil, "ping received: the webhook works", nil
	default:
		return nil, "ignored: " + ev + " is not a push event", nil
	}
	var p struct {
		Ref     string `json:"ref"`
		After   string `json:"after"`
		Deleted bool   `json:"deleted"`
		Pusher  struct {
			Name     string `json:"name"`
			Login    string `json:"login"`
			Username string `json:"username"`
		} `json:"pusher"`
		UserName   string `json:"user_name"` // GitLab
		HeadCommit *struct {
			Message string `json:"message"`
		} `json:"head_commit"`
		Commits []struct {
			ID      string `json:"id"`
			Message string `json:"message"`
		} `json:"commits"`
	}
	if strings.HasPrefix(strings.TrimSpace(h.Get("Content-Type")), "application/x-www-form-urlencoded") {
		return nil, "", errors.New("the webhook sends form data: set its content type to application/json")
	}
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, "", errors.New("the body is not a JSON push event")
	}
	if p.Ref == "" || p.After == "" {
		return nil, "ignored: not a push event", nil
	}
	push = &Push{Ref: p.Ref, After: strings.ToLower(p.After), Deleted: p.Deleted || strings.Trim(p.After, "0") == ""}
	for _, n := range []string{p.Pusher.Name, p.Pusher.Login, p.Pusher.Username, p.UserName} {
		if n != "" {
			push.Pusher = n
			break
		}
	}
	if p.HeadCommit != nil {
		push.Message = firstLine(p.HeadCommit.Message)
	} else {
		for _, c := range p.Commits {
			if c.ID == p.After {
				push.Message = firstLine(c.Message)
			}
		}
	}
	if !push.Deleted && !commitRe.MatchString(push.After) {
		return nil, "", errors.New("the push event names no valid commit")
	}
	return push, "", nil
}
