package s3

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"

	"h3terraform/internal/client"
)

// S3 access keys v2 (h3s3 feat/s3-access-keys-v2, flag H3S3_ACCESS_KEYS_ENABLED): keys of a project with their own
// access level and bucket scope. Public API /api/s3/v1/projects/{project_id}/keys, API-key scopes
// s3-keys:<level> together with s3:<level> (h3ars checks s3:<level> by the path; "*" and "s3:*" alone do not grant them). Errors are problem+json (ADR-0009).

// AccessLevels are the access levels a key can be created with ("custom" only comes from the API).
var AccessLevels = []string{"full", "read_only", "write_only", "read_write"}

// ScopeTypes are the kinds of bucket scope.
var ScopeTypes = []string{"all", "buckets", "prefix"}

// MaxBucketsPerKey is the default limit of buckets of one key.
const MaxBucketsPerKey = 20

var accessKeyNameRe = regexp.MustCompile(`^[a-z0-9-]{1,63}$`)

// ValidAccessKeyName reports whether h3s3 accepts the key name.
func ValidAccessKeyName(n string) bool { return accessKeyNameRe.MatchString(n) }

// AccessKeyScope is the scope of a key.
type AccessKeyScope struct {
	Type    string   `json:"type"`
	Buckets []string `json:"buckets"`
	Prefix  string   `json:"prefix"`
}

// AccessKey is the Key object of h3s3.
type AccessKey struct {
	KeyID            string         `json:"key_id"`
	ProjectID        string         `json:"project_id"`
	Name             string         `json:"name"`
	Description      string         `json:"description"`
	Access           string         `json:"access"`
	Permissions      []string       `json:"permissions"`
	Scope            AccessKeyScope `json:"scope"`
	AccessKeyID      string         `json:"access_key_id"`
	Status           string         `json:"status"`
	CreatedAt        string         `json:"created_at"`
	ExpiresAt        *string        `json:"expires_at"`
	IgnorePublicACLs bool           `json:"ignore_public_acls"`
	SecretAccessKey  string         `json:"secret_access_key,omitempty"`
	EndpointURL      string         `json:"endpoint_url,omitempty"`
}

type createAccessKeyRequest struct {
	Name             string         `json:"name"`
	Description      string         `json:"description,omitempty"`
	Access           string         `json:"access"`
	Scope            AccessKeyScope `json:"scope"`
	ExpiresAt        *string        `json:"expires_at,omitempty"`
	IgnorePublicACLs bool           `json:"ignore_public_acls,omitempty"`
}

func accessKeysPath(project string) string {
	return "/api/s3/v1/projects/" + url.PathEscape(project) + "/keys"
}

func accessKeyPath(project, keyID string) string {
	return accessKeysPath(project) + "/" + url.PathEscape(keyID)
}

func newIdempotencyKey() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// repeatedKeyID is the key_id of a 409 CONFLICT answer to a repeated Idempotency-Key: the key was created by an
// earlier attempt whose answer (with the secret) was lost.
func repeatedKeyID(err error) string {
	h, ok := client.AsHTTPError(err)
	if !ok || h.StatusCode != 409 || h.Code() != "CONFLICT" {
		return ""
	}
	var b struct {
		KeyID string `json:"key_id"`
	}
	_ = json.Unmarshal([]byte(h.Body), &b)
	return b.KeyID
}

// createAccessKey sends the create with an Idempotency-Key. When a retry of the client meets the key made by the
// first attempt (409 with key_id), the secret of that key is lost: it is revoked and an error asks to apply again.
func createAccessKey(ctx context.Context, c *client.Client, project string, body createAccessKeyRequest) (*AccessKey, error) {
	var k AccessKey
	opts := &client.Options{Headers: map[string]string{"Idempotency-Key": newIdempotencyKey()}}
	err := c.DoWith(ctx, "POST", accessKeysPath(project), nil, body, &k, opts)
	if id := repeatedKeyID(err); id != "" {
		derr := c.Do(ctx, "DELETE", accessKeyPath(project, id), nil, nil, nil)
		if derr != nil && !client.IsNotFound(derr) {
			return nil, fmt.Errorf("ключ %s создан повторной попыткой, но ответ с секретом потерян, и отозвать его не удалось "+
				"(%v). Отзовите его: h3 s3 key revoke %s, затем повторите apply", id, derr, id)
		}
		return nil, fmt.Errorf("ответ на создание ключа потерян (повтор после сетевой ошибки), секрет ключа %s неизвестен; "+
			"ключ отозван. Повторите apply", id)
	}
	if err != nil {
		return nil, err
	}
	return &k, nil
}

// explainAccessKey adds a hint to the API errors whose reason is known.
func explainAccessKey(err error) error {
	h, ok := client.AsHTTPError(err)
	if !ok {
		return err
	}
	code := h.Code()
	switch {
	case h.StatusCode == 401:
		return fmt.Errorf("%w\nКлюч API не принят. Проверьте key_id и secret_key", err)
	case code == "FEATURE_DISABLED":
		return fmt.Errorf("%w\nКлючи доступа S3 ещё не включены для этого проекта", err)
	case code == "SCOPE_DENIED" || (h.StatusCode == 403 && code != "QUOTA_EXCEEDED"):
		return fmt.Errorf("%w\nКлючу API нужны оба scope одного уровня: s3-keys:<уровень> и s3:<уровень> — read (чтение), "+
			"write (создание и изменение), delete (отзыв). Одни \"*\" и \"s3:*\" управление ключами S3 не дают", err)
	case code == "QUOTA_EXCEEDED":
		return fmt.Errorf("%w\nДостигнут лимит ключей (по умолчанию 20 на проект и 20 на бакет). Отзовите ненужные ключи", err)
	case code == "ALREADY_EXISTS":
		return fmt.Errorf("%w\nЖивой ключ с таким именем уже есть в проекте. Выберите другое имя или импортируйте ключ: "+
			"terraform import <адрес> <project_id>/<key_id> (секрета после импорта не будет)", err)
	case code == "CONFLICT":
		return fmt.Errorf("%w\nКлюч отозван или истёк и не меняется. Пересоздайте его: terraform apply -replace=<адрес>", err)
	}
	return err
}
