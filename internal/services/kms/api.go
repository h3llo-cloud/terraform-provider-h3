// Package kms: KMS keys of a project (h3bao /api/kms/v1, swagger in
// h3bao internal/api/http/kms.go). Keys live in OpenBao transit in the
// project namespace; the key material never leaves the platform.
package kms

import (
	"context"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"h3terraform/internal/client"
)

// Algorithms of the API.
var Algorithms = []string{"aes256-gcm", "rsa-3072", "ecdsa-p256"}

// DefaultAlgorithm is what h3bao picks when none is set.
const DefaultAlgorithm = "aes256-gcm"

// MinRotationPeriod and MaxRotationPeriod are the bounds of automatic rotation in h3bao.
const (
	MinRotationPeriod = 24 * time.Hour
	MaxRotationPeriod = 10 * 365 * 24 * time.Hour
)

var keyNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

// ValidName reports whether the key name is accepted by h3bao.
func ValidName(n string) bool { return keyNameRe.MatchString(n) && !strings.Contains(n, "..") }

// KeyVersion is one version of a key.
type KeyVersion struct {
	Version   int64     `json:"version"`
	CreatedAt time.Time `json:"createdAt"`
}

// Key is the h3bao KeyResponse.
type Key struct {
	Name                 string       `json:"name"`
	Algorithm            string       `json:"algorithm"`
	PrimaryVersion       int64        `json:"primaryVersion"`
	MinDecryptionVersion int64        `json:"minDecryptionVersion"`
	DeletionProtection   bool         `json:"deletionProtection"`
	RotationPeriod       string       `json:"rotationPeriod,omitempty"`
	Versions             []KeyVersion `json:"versions"`
}

type createKeyRequest struct {
	Name               string `json:"name"`
	Algorithm          string `json:"algorithm,omitempty"`
	RotationPeriod     string `json:"rotationPeriod,omitempty"`
	DeletionProtection *bool  `json:"deletionProtection,omitempty"`
}

type updateKeyRequest struct {
	RotationPeriod     *string `json:"rotationPeriod,omitempty"`
	DeletionProtection *bool   `json:"deletionProtection,omitempty"`
}

type publicKeyResponse struct {
	PublicKey  string `json:"publicKey"`
	KeyVersion int64  `json:"keyVersion"`
}

const keysPath = "/api/kms/v1/keys"

func keyPath(name string) string { return keysPath + "/" + url.PathEscape(name) }

func projectQuery(project string) map[string]string { return map[string]string{"projectId": project} }

// ParsePeriod parses a rotation period; "" and "0" mean no automatic rotation.
func ParsePeriod(s string) (time.Duration, error) {
	if s == "" || s == "0" {
		return 0, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("%q: нужна длительность Go, например 720h (30 дней)", s)
	}
	if d != 0 && (d < MinRotationPeriod || d > MaxRotationPeriod) {
		return 0, fmt.Errorf("%q: период автоматической ротации от 24h до 87600h (10 лет), 0 — выключена", s)
	}
	return d, nil
}

// samePeriod reports whether two spellings mean the same period ("720h" and "720h0m0s"; "" and "0").
func samePeriod(a, b string) bool {
	da, ea := ParsePeriod(a)
	db, eb := ParsePeriod(b)
	return ea == nil && eb == nil && da == db
}

// shortPeriod spells an API period ("720h0m0s") the way it is usually configured ("720h").
func shortPeriod(s string) string {
	d, err := ParsePeriod(s)
	if err != nil || d == 0 {
		return s
	}
	switch {
	case d%time.Hour == 0:
		return fmt.Sprintf("%dh", d/time.Hour)
	case d%time.Minute == 0:
		return fmt.Sprintf("%dm", d/time.Minute)
	}
	return s
}

// apiAbsent: the KMS routes answer 404 when KMS is off on the contour.
func apiAbsent(ctx context.Context, c *client.Client, project string) bool {
	return client.IsNotFound(c.Do(ctx, "GET", keysPath, projectQuery(project), nil, nil))
}

func errAPIAbsent(project string) error {
	return fmt.Errorf("API KMS недоступно (ответ 404 на список ключей проекта %s). "+
		"Ресурсы в состоянии не тронуты; повторите, когда KMS включат на площадке", project)
}

// explain turns API errors into a hint where the reason is known.
func explain(err error) error {
	h, ok := client.AsHTTPError(err)
	if !ok {
		return err
	}
	switch {
	case h.StatusCode == 401:
		return fmt.Errorf("%w\nКлюч API не принят. Проверьте key_id и secret_key", err)
	case h.StatusCode == 403 && strings.Contains(h.Body, "KMS_NOT_ENABLED"):
		return fmt.Errorf("%w\nKMS (PREVIEW) ещё не включён для этого проекта", err)
	case h.StatusCode == 403:
		return fmt.Errorf("%w\nНет прав на ключи KMS проекта. Нужен scope ключа API kms:read (чтение), "+
			"kms:write (создание и изменение) или kms:delete (удаление)", err)
	case h.StatusCode == 409 && strings.Contains(h.Body, "KEY_DELETION_PROTECTED"):
		return fmt.Errorf("%w\nКлюч защищён от удаления. Задайте deletion_protection = false, выполните apply, "+
			"затем удаляйте. Помните: после удаления ключа всё, что им зашифровано, расшифровать нельзя", err)
	case h.StatusCode == 409 && strings.Contains(h.Body, "LIMIT_KMS_KEYS"):
		return fmt.Errorf("%w\nДостигнут лимит ключей KMS в проекте (100)", err)
	case h.StatusCode == 409 && strings.Contains(h.Body, "NAME_TAKEN"):
		return fmt.Errorf("%w\nКлюч с таким именем уже есть в проекте; импортируйте его: "+
			"terraform import <адрес> <project_id>/<name>", err)
	case h.StatusCode == 400 && strings.Contains(h.Body, "KMS_OPERATION_UNSUPPORTED"):
		return fmt.Errorf("%w\nОперация не поддерживается типом ключа: публичный ключ есть только у rsa-3072 и ecdsa-p256", err)
	}
	return err
}
