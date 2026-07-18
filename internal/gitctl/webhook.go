package gitctl

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"
	"strings"
)

// WebhookHandler builds an http.Handler that validates an HMAC-SHA256
// signature (compatible with GitHub's `X-Hub-Signature-256` and GitLab's
// token header via secret comparison) and invokes onPush when a push event
// arrives. Any signature/method problem is rejected before onPush runs.
func WebhookHandler(secret string, onPush func()) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 5<<20))
		if err != nil {
			http.Error(w, "cannot read body", http.StatusBadRequest)
			return
		}

		if secret != "" {
			if !validSignature(secret, body, r.Header.Get("X-Hub-Signature-256")) &&
				subtleEqual(r.Header.Get("X-Gitlab-Token"), secret) == false {
				slog.Warn("webhook signature verification failed", "remote", r.RemoteAddr)
				http.Error(w, "invalid signature", http.StatusUnauthorized)
				return
			}
		}

		slog.Info("webhook received, triggering reconciliation", "event", r.Header.Get("X-GitHub-Event"))
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte("reconciliation triggered\n"))

		go onPush()
	})
}

func validSignature(secret string, body []byte, header string) bool {
	if header == "" {
		return false
	}
	const prefix = "sha256="
	if !strings.HasPrefix(header, prefix) {
		return false
	}
	given, err := hex.DecodeString(strings.TrimPrefix(header, prefix))
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	expected := mac.Sum(nil)
	return hmac.Equal(given, expected)
}

func subtleEqual(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return hmac.Equal([]byte(a), []byte(b))
}
