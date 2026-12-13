package client

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// CI federation (h3sts, IAM wave F): a CI job OIDC token is exchanged for a session
// key of a service account; the key is refreshed shortly before it expires.

// Credentials supplies the key that signs a request.
type Credentials interface {
	Get(ctx context.Context) (keyID, secretKey string, err error)
}

// FederationConfig configures FederatedCredentials.
type FederationConfig struct {
	Endpoint       string                 // API endpoint (https://api.h3llo.cloud)
	Token          func() (string, error) // returns the current OIDC token (re-read on each exchange)
	ServiceAccount string
	ProviderID     string
	TTL            time.Duration // 0 = maximum of the binding
	HTTPClient     *http.Client
}

// FederatedCredentials exchanges the token on first use and again 5 minutes before
// the session key expires.
type FederatedCredentials struct {
	cfg FederationConfig
	now func() time.Time

	mu      sync.Mutex
	keyID   string
	secret  string
	expires time.Time
	project string
}

// NewFederatedCredentials builds the source; nothing is exchanged until Get.
func NewFederatedCredentials(cfg FederationConfig) *FederatedCredentials {
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = &http.Client{Timeout: 30 * time.Second}
	}
	return &FederatedCredentials{cfg: cfg, now: time.Now}
}

const federationRefreshBefore = 5 * time.Minute

// Get returns a valid session key, exchanging the token when needed.
func (f *FederatedCredentials) Get(ctx context.Context) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.keyID != "" && f.now().Add(federationRefreshBefore).Before(f.expires) {
		return f.keyID, f.secret, nil
	}
	if err := f.exchange(ctx); err != nil {
		return "", "", err
	}
	return f.keyID, f.secret, nil
}

// ProjectID is the project of the service account (known after the first Get).
func (f *FederatedCredentials) ProjectID(ctx context.Context) (string, error) {
	if _, _, err := f.Get(ctx); err != nil {
		return "", err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.project, nil
}

func (f *FederatedCredentials) exchange(ctx context.Context) error {
	token, err := f.cfg.Token()
	if err != nil {
		return fmt.Errorf("oidc token: %w", err)
	}
	if strings.TrimSpace(token) == "" {
		return fmt.Errorf("oidc token is empty")
	}
	body := map[string]any{
		"grant_type":           "urn:ietf:params:oauth:grant-type:token-exchange",
		"subject_token_type":   "urn:ietf:params:oauth:token-type:jwt",
		"subject_token":        strings.TrimSpace(token),
		"requested_token_type": "urn:h3:token-type:hmac-key",
	}
	if f.cfg.ServiceAccount != "" {
		body["service_account"] = f.cfg.ServiceAccount
	}
	if f.cfg.ProviderID != "" {
		body["provider"] = f.cfg.ProviderID
	}
	if f.cfg.TTL > 0 {
		body["requested_ttl"] = int64(f.cfg.TTL / time.Second)
	}
	b, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(f.cfg.Endpoint, "/")+"/api/sts/v1/federation:exchange", bytes.NewReader(b))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := f.cfg.HTTPClient.Do(req)
	if err != nil {
		return fmt.Errorf("federation exchange: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error     string `json:"error"`
			RequestID string `json:"request_id"`
		}
		_ = json.Unmarshal(raw, &e)
		return fmt.Errorf("federation exchange refused: %s (HTTP %d, request_id %s); see the IAM journal of the project", e.Error, resp.StatusCode, e.RequestID)
	}
	var s struct {
		KeyID     string    `json:"key_id"`
		SecretKey string    `json:"secret_key"`
		ExpiresAt time.Time `json:"expires_at"`
		ProjectID string    `json:"project_id"`
	}
	if err := json.Unmarshal(raw, &s); err != nil || s.KeyID == "" || s.SecretKey == "" {
		return fmt.Errorf("federation exchange: unexpected answer")
	}
	f.keyID, f.secret, f.expires, f.project = s.KeyID, s.SecretKey, s.ExpiresAt, s.ProjectID
	return nil
}

// TokenFromEnvOrFile returns a token reader: the value of env, else the content of file.
func TokenFromEnvOrFile(env, file string) func() (string, error) {
	return func() (string, error) {
		if env != "" {
			if v := strings.TrimSpace(os.Getenv(env)); v != "" {
				return v, nil
			}
		}
		if file != "" {
			b, err := os.ReadFile(file)
			if err != nil {
				return "", err
			}
			return strings.TrimSpace(string(b)), nil
		}
		return "", fmt.Errorf("no OIDC token: set %s or a token file", env)
	}
}
