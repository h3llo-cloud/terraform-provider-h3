package iam

// Role catalog, role bindings and custom roles of a workspace (h3iam IAM wave D,
// platform/iam-gap-2026-12-13.md §6). All paths and wire types of the roles API
// live in this file.

import (
	"context"
	"fmt"
	"net/url"
	"time"

	"h3terraform/internal/client"
)

// CatalogRole is one role of GET …/roles.
type CatalogRole struct {
	ID            string   `json:"id"`
	Kind          string   `json:"kind"`
	Title         string   `json:"title"`
	Description   string   `json:"description"`
	Service       string   `json:"service"`
	Permissions   []string `json:"permissions"`
	Rights        []string `json:"rights"`
	Scopes        []string `json:"scopes"`
	ResourceTypes []string `json:"resource_types"`
	BindVia       string   `json:"bind_via"`
}

// CatalogPermission is one permission of GET …/roles.
type CatalogPermission struct {
	ID          string `json:"id"`
	Service     string `json:"service"`
	Verb        string `json:"verb"`
	Title       string `json:"title"`
	Description string `json:"description"`
}

// RoleBinding is the h3iam role binding object.
type RoleBinding struct {
	ID          string    `json:"id"`
	WorkspaceID string    `json:"workspace_id"`
	Role        string    `json:"role"`
	SubjectType string    `json:"subject_type"`
	SubjectID   string    `json:"subject_id"`
	ScopeType   string    `json:"scope_type"`
	ScopeID     string    `json:"scope_id"`
	SRN         string    `json:"srn"`
	Cedar       string    `json:"cedar"`
	CreatedBy   string    `json:"created_by"`
	CreatedAt   time.Time `json:"created_at"`
}

type roleBindingRequest struct {
	Role        string `json:"role"`
	SubjectType string `json:"subject_type"`
	SubjectID   string `json:"subject_id"`
	ScopeType   string `json:"scope_type"`
	ScopeID     string `json:"scope_id,omitempty"`
	SRN         string `json:"srn,omitempty"`
}

// CustomRole is the h3iam custom role object.
type CustomRole struct {
	ID          string    `json:"id"`
	WorkspaceID string    `json:"workspace_id"`
	Name        string    `json:"name"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	Permissions []string  `json:"permissions"`
	Version     flexInt   `json:"version"`
	CreatedBy   string    `json:"created_by"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type customRoleRequest struct {
	Name        string   `json:"name,omitempty"`
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Permissions []string `json:"permissions"`
	Version     int64    `json:"version,omitempty"`
}

// BindingScopeTypes are the scopes of a role binding.
var BindingScopeTypes = []string{"workspace", "project", "resource"}

func wsRoleCatalogPath(ws string) string { return wsBase(ws) + "/roles" }

func roleBindingsPath(ws string) string { return wsBase(ws) + "/role-bindings" }

func roleBindingPath(ws, id string) string { return roleBindingsPath(ws) + "/" + url.PathEscape(id) }

func customRolesPath(ws string) string { return wsBase(ws) + "/custom-roles" }

func customRolePath(ws, name string) string { return customRolesPath(ws) + "/" + url.PathEscape(name) }

// RolesAccessNote is appended to the descriptions of the role resources.
const RolesAccessNote = "Роли на ресурс и кастомные роли включаются по workspace: пока они не включены, API отвечает " +
	"404, и провайдер сообщает об этом ошибкой, а не удаляет ресурсы из состояния. Привязки действуют на доступ после " +
	"перевода workspace в режим PDP."

// rolesAbsent reports whether the roles API answers 404 for the whole workspace.
func rolesAbsent(ctx context.Context, c *client.Client, ws string) bool {
	return client.IsNotFound(c.Do(ctx, "GET", wsRoleCatalogPath(ws), nil, nil, nil))
}

func errRolesAbsent(ws string) error {
	return fmt.Errorf("роли на ресурс IAM недоступны для workspace %s (ответ 404 на каталог ролей). "+
		"Ресурсы в состоянии не тронуты; повторите, когда функцию включат для workspace", ws)
}

// customRolesAbsent: the custom roles routes answer 404 for the whole workspace.
func customRolesAbsent(ctx context.Context, c *client.Client, ws string) bool {
	return client.IsNotFound(c.Do(ctx, "GET", customRolesPath(ws), nil, nil, nil))
}

func errCustomRolesAbsent(ws string) error {
	return fmt.Errorf("кастомные роли IAM недоступны для workspace %s (ответ 404 на список). "+
		"Ресурсы в состоянии не тронуты; повторите, когда кастомные роли включат для workspace", ws)
}

// explainRoles turns API errors of the roles API into a hint where the reason is known.
func explainRoles(err error) error {
	h, ok := client.AsHTTPError(err)
	if !ok {
		return err
	}
	switch h.StatusCode {
	case 401:
		return fmt.Errorf("%w\nКлюч API не принят. Проверьте key_id и secret_key", err)
	case 403:
		return fmt.Errorf("%w\nНет прав. Роли на workspace и кастомные роли меняют OWNER и COMP-ADM, роли на проект и "+
			"его ресурсы — ещё администратор проекта. Ключу нужен scope iam:read, iam:write или iam:delete; один из "+
			"проектов ключа должен быть в этом workspace", err)
	}
	return err
}
