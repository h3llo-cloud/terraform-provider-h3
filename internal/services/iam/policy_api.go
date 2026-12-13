package iam

// JSON IAM policies of a workspace and their attachments (h3iam, design
// platform/iam-parity-design-2026-12-06.md §2.6). All paths and wire types of
// the policy API live in this file, so a change of the contract is one edit.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"h3terraform/internal/client"
)

// Policy is the h3iam policy object; Document is the JSON policy itself.
type Policy struct {
	ID          string          `json:"id"`
	WorkspaceID string          `json:"workspace_id"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Document    json.RawMessage `json:"document"`
	Version     flexInt         `json:"version"`
	CreatedBy   string          `json:"created_by"`
	CreatedAt   time.Time       `json:"created_at"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

// policyRequest is the body of POST and PUT …/policies.
type policyRequest struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Document    json.RawMessage `json:"document"`
}

// PolicyAttachment binds a policy to a subject on a scope.
type PolicyAttachment struct {
	ID          string    `json:"id"`
	PolicyID    string    `json:"policy_id"`
	SubjectType string    `json:"subject_type"`
	SubjectID   string    `json:"subject_id"`
	ScopeType   string    `json:"scope_type"`
	ScopeID     string    `json:"scope_id"`
	CreatedBy   string    `json:"created_by"`
	CreatedAt   time.Time `json:"created_at"`
}

type attachmentRequest struct {
	SubjectType string `json:"subject_type"`
	SubjectID   string `json:"subject_id"`
	ScopeType   string `json:"scope_type"`
	ScopeID     string `json:"scope_id"`
}

// PolicyIssue is one validation error or warning, Path is a JSON path in the document.
type PolicyIssue struct {
	Path    string `json:"path"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (i PolicyIssue) String() string {
	var b strings.Builder
	if i.Path != "" {
		b.WriteString(i.Path + ": ")
	}
	b.WriteString(i.Message)
	if i.Code != "" {
		b.WriteString(" (" + i.Code + ")")
	}
	return b.String()
}

// PolicyValidation is the answer of …/policies:validate.
type PolicyValidation struct {
	Valid    bool          `json:"valid"`
	Errors   []PolicyIssue `json:"errors"`
	Warnings []PolicyIssue `json:"warnings"`
	Cedar    string        `json:"cedar"`
}

// Subject and scope kinds of an attachment.
var (
	SubjectTypes = []string{"user", "group", "service_account"}
	ScopeTypes   = []string{"workspace", "project"}
)

// Limits of §2.6, checked before the request for a quicker error.
const (
	PolicyMaxBytes      = 10 * 1024
	PolicyMaxStatements = 20
)

// flexInt decodes a number or a numeric string (the version type is not fixed in the contract yet).
type flexInt int64

func (v *flexInt) UnmarshalJSON(b []byte) error {
	s := strings.Trim(string(b), `"`)
	if s == "" || s == "null" {
		*v = 0
		return nil
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return fmt.Errorf("version %s: %w", b, err)
	}
	*v = flexInt(n)
	return nil
}

func wsBase(ws string) string { return "/api/iam/v1/workspaces/" + url.PathEscape(ws) }

func policiesPath(ws string) string { return wsBase(ws) + "/policies" }

func policyPath(ws, id string) string { return policiesPath(ws) + "/" + url.PathEscape(id) }

func validatePath(ws string) string { return policiesPath(ws) + ":validate" }

func attachmentsPath(ws, policy string) string { return policyPath(ws, policy) + "/attachments" }

func attachmentPath(ws, policy, id string) string {
	return attachmentsPath(ws, policy) + "/" + url.PathEscape(id)
}

// PolicyAccessNote is appended to the descriptions of the policy resources.
const PolicyAccessNote = "JSON-политики включаются по workspace: пока они не включены, API отвечает 404, и провайдер " +
	"сообщает об этом ошибкой, а не удаляет ресурсы из состояния. Политики действуют на доступ после перевода " +
	"workspace в режим PDP; до этого они проверяются и доступны в симуляторе, но решений не меняют."

func getPolicy(ctx context.Context, c *client.Client, ws, id string) (*Policy, error) {
	var p Policy
	if err := c.Do(ctx, "GET", policyPath(ws, id), nil, nil, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

func listAttachments(ctx context.Context, c *client.Client, ws, policy string) ([]PolicyAttachment, error) {
	var out struct {
		Attachments []PolicyAttachment `json:"attachments"`
	}
	if err := c.Do(ctx, "GET", attachmentsPath(ws, policy), nil, nil, &out); err != nil {
		return nil, err
	}
	return out.Attachments, nil
}

func validatePolicy(ctx context.Context, c *client.Client, ws string, doc json.RawMessage) (*PolicyValidation, error) {
	var out PolicyValidation
	if err := c.Do(ctx, "POST", validatePath(ws), nil, struct {
		Document json.RawMessage `json:"document"`
	}{doc}, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// policiesAbsent reports whether the policy API answers 404 for the whole
// workspace (feature not enabled): then a 404 on one object says nothing.
func policiesAbsent(ctx context.Context, c *client.Client, ws string) bool {
	return client.IsNotFound(c.Do(ctx, "GET", policiesPath(ws), nil, nil, nil))
}

func errPoliciesAbsent(ws string) error {
	return fmt.Errorf("JSON-политики IAM недоступны для workspace %s (ответ 404 на список политик). "+
		"Ресурсы в состоянии не тронуты; повторите, когда политики включат для workspace", ws)
}

// explainPolicy turns API errors of the policy API into a hint where the reason is known.
func explainPolicy(err error) error {
	h, ok := client.AsHTTPError(err)
	if !ok {
		return err
	}
	switch h.StatusCode {
	case 401:
		return fmt.Errorf("%w\nКлюч API не принят. Проверьте key_id и secret_key", err)
	case 403:
		return fmt.Errorf("%w\nНет прав на политики workspace. Нужны права администратора workspace (OWNER или "+
			"COMP-ADM) и scope ключа iam:read (чтение), iam:write (изменения) или iam:delete (удаление); "+
			"один из проектов ключа должен быть в этом workspace", err)
	}
	return err
}

// checkPolicyDocument checks what can be checked offline: a JSON object
// within the size and statement limits. The server validator is the authority.
func checkPolicyDocument(doc string) error {
	if len(doc) > PolicyMaxBytes*2 {
		// The normalized form is what counts; a pretty-printed heredoc may be larger.
		return fmt.Errorf("документ больше %d КБ", PolicyMaxBytes/1024)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal([]byte(doc), &obj); err != nil {
		return fmt.Errorf("нужен JSON-объект: %v", err)
	}
	norm := []byte(doc)
	if c, err := json.Marshal(obj); err == nil {
		norm = c
	}
	if len(norm) > PolicyMaxBytes {
		return fmt.Errorf("документ %d байт, допустимо не больше %d", len(norm), PolicyMaxBytes)
	}
	if raw, ok := obj["statements"]; ok {
		var st []json.RawMessage
		if err := json.Unmarshal(raw, &st); err != nil {
			return fmt.Errorf("statements: нужен массив")
		}
		if len(st) == 0 {
			return fmt.Errorf("statements: нужен хотя бы один statement")
		}
		if len(st) > PolicyMaxStatements {
			return fmt.Errorf("statements: %d, допустимо не больше %d", len(st), PolicyMaxStatements)
		}
	} else {
		return fmt.Errorf("нет поля statements")
	}
	return nil
}

func joinIssues(issues []PolicyIssue) string {
	lines := make([]string, len(issues))
	for i, is := range issues {
		lines[i] = "- " + is.String()
	}
	return strings.Join(lines, "\n")
}
