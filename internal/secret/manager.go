// Package secret implements the "Secret Manager" component: bootstrap
// tokens, certificate material references, and Vault integration. It never
// exposes root secrets to callers outside this package's storage boundary.
package secret

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// Manager is the abstract secret backend.
type Manager interface {
	// GenerateBootstrapToken creates and stores a new random bootstrap
	// token under name (e.g. "vault-unseal", "etcd-join"), returning it.
	GenerateBootstrapToken(name string) (string, error)
	// GetSecret retrieves a previously stored value.
	GetSecret(name string) (string, bool, error)
	// PutSecret stores an arbitrary secret value.
	PutSecret(name, value string) error
}

// LocalManager stores secrets as 0600 files under a local directory. This is
// intended for AIO/dev deployments and as a bootstrap-before-Vault-is-up
// mechanism; it is not a substitute for Vault in HA/production clusters.
type LocalManager struct {
	Dir string
}

func NewLocalManager(dir string) (*LocalManager, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("creating secret dir: %w", err)
	}
	return &LocalManager{Dir: dir}, nil
}

func (m *LocalManager) path(name string) string {
	return filepath.Join(m.Dir, name+".secret")
}

func (m *LocalManager) GenerateBootstrapToken(name string) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(b)
	if err := m.PutSecret(name, token); err != nil {
		return "", err
	}
	return token, nil
}

func (m *LocalManager) GetSecret(name string) (string, bool, error) {
	data, err := os.ReadFile(m.path(name))
	if err != nil {
		if os.IsNotExist(err) {
			return "", false, nil
		}
		return "", false, err
	}
	return string(data), true, nil
}

func (m *LocalManager) PutSecret(name, value string) error {
	return os.WriteFile(m.path(name), []byte(value), 0o600)
}

// VaultManager talks directly to Vault's HTTP KV-v2 API using net/http, so
// Ignite does not need the hashicorp/vault SDK (and its dependency tree) as
// a build dependency. Configure via VAULT_ADDR / VAULT_TOKEN env vars or the
// fields below.
type VaultManager struct {
	Addr      string // e.g. https://vault.internal:8200
	Token     string
	MountPath string // KV-v2 mount, default "secret"
	Client    *http.Client
}

func NewVaultManager(addr, token, mount string) *VaultManager {
	if mount == "" {
		mount = "secret"
	}
	return &VaultManager{
		Addr:      addr,
		Token:     token,
		MountPath: mount,
		Client:    &http.Client{Timeout: 10 * time.Second},
	}
}

func (v *VaultManager) url(name string) string {
	return fmt.Sprintf("%s/v1/%s/data/%s", v.Addr, v.MountPath, name)
}

func (v *VaultManager) GenerateBootstrapToken(name string) (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(b)
	if err := v.PutSecret(name, token); err != nil {
		return "", err
	}
	return token, nil
}

func (v *VaultManager) PutSecret(name, value string) error {
	body, _ := json.Marshal(map[string]any{"data": map[string]string{"value": value}})
	req, err := http.NewRequest(http.MethodPost, v.url(name), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("X-Vault-Token", v.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := v.Client.Do(req)
	if err != nil {
		return fmt.Errorf("vault put %s: %w", name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("vault put %s: status %d: %s", name, resp.StatusCode, b)
	}
	return nil
}

func (v *VaultManager) GetSecret(name string) (string, bool, error) {
	req, err := http.NewRequest(http.MethodGet, v.url(name), nil)
	if err != nil {
		return "", false, err
	}
	req.Header.Set("X-Vault-Token", v.Token)
	resp, err := v.Client.Do(req)
	if err != nil {
		return "", false, fmt.Errorf("vault get %s: %w", name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return "", false, nil
	}
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(resp.Body)
		return "", false, fmt.Errorf("vault get %s: status %d: %s", name, resp.StatusCode, b)
	}
	var parsed struct {
		Data struct {
			Data struct {
				Value string `json:"value"`
			} `json:"data"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&parsed); err != nil {
		return "", false, err
	}
	return parsed.Data.Data.Value, true, nil
}
