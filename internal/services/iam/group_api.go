package iam

// Groups, group members and access bindings of a workspace (h3iam IAM wave 1/B,
// platform/iam-parity-design-2026-12-06.md), the roles catalogue and whoami.
// All paths and wire types of these APIs live in this file.

import (
	"context"
	"fmt"
	"net/url"
	"time"

	"h3terraform/internal/client"
)

// Group is a group of users of a workspace.
type Group struct {
	ID          string    `json:"id"`
	WorkspaceID string    `json:"workspace_id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	MemberCount int64     `json:"member_count"`
	CreatedBy   string    `json:"created_by"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// GroupMember is one user of a group.
type GroupMember struct {
	UserID  string    `json:"user_id"`
	AddedBy string    `json:"added_by"`
	AddedAt time.Time `json:"added_at"`
}

// AccessBinding is a built-in role bound to a subject on a workspace or project.
type AccessBinding struct {
	ID           string    `json:"id"`
	WorkspaceID  string    `json:"workspace_id"`
	Role         string    `json:"role"`
	SubjectType  string    `json:"subject_type"`
	SubjectID    string    `json:"subject_id"`
	ResourceType string    `json:"resource_type"`
	ResourceID   string    `json:"resource_id"`
	CreatedBy    string    `json:"created_by"`
	CreatedAt    time.Time `json:"created_at"`
}

type bindingRef struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

type bindingRequest struct {
	Role     string     `json:"role"`
	Subject  bindingRef `json:"subject"`
	Resource bindingRef `json:"resource"`
}

// Role is one built-in role of GET /api/iam/v1/roles.
type Role struct {
	Code                   string   `json:"code"`
	Scope                  string   `json:"scope"`
	Title                  string   `json:"title"`
	Description            string   `json:"description"`
	Permissions            []string `json:"permissions"`
	Bindable               bool     `json:"bindable"`
	ServiceAccountBindable bool     `json:"service_account_bindable"`
	BusinessOnly           bool     `json:"business_only"`
}

// Permission is one right of the catalogue.
type Permission struct {
	Code        string `json:"code"`
	Description string `json:"description"`
}

// RolesCatalogue is the answer of GET /api/iam/v1/roles.
type RolesCatalogue struct {
	Roles       []Role       `json:"roles"`
	Permissions []Permission `json:"permissions"`
}

// Whoami is the answer of GET /api/iam/v1/whoami.
type Whoami struct {
	PrincipalType string `json:"principal_type"`
	UserID        string `json:"user_id"`
	Auth          string `json:"auth"`
	Key           *struct {
		KeyID      string   `json:"key_id"`
		ProjectIDs []string `json:"project_ids"`
		Scopes     []string `json:"scopes"`
		Unscoped   bool     `json:"unscoped"`
	} `json:"key"`
	Workspaces []struct {
		ID    string   `json:"id"`
		Type  string   `json:"type"`
		Roles []string `json:"roles"`
	} `json:"workspaces"`
}

// Binding resource kinds.
var BindingResourceTypes = []string{"workspace", "project"}

const (
	rolesPath  = "/api/iam/v1/roles"
	whoamiPath = "/api/iam/v1/whoami"
)

func groupsPath(ws string) string { return wsBase(ws) + "/groups" }

func groupPath(ws, id string) string { return groupsPath(ws) + "/" + url.PathEscape(id) }

func groupMembersPath(ws, id string) string { return groupPath(ws, id) + "/members" }

func groupMemberPath(ws, id, user string) string {
	return groupMembersPath(ws, id) + "/" + url.PathEscape(user)
}

func bindingsPath(ws string) string { return wsBase(ws) + "/access-bindings" }

func bindingPath(ws, id string) string { return bindingsPath(ws) + "/" + url.PathEscape(id) }

// GroupAccessNote is appended to the descriptions of groups and bindings.
const GroupAccessNote = "Доступно во всех workspace, включая личные (там группами и привязками управляет владелец " +
	"или COMP-ADM). Группы и привязки ролей пока не меняют решения о доступе: права решают роли «Команды» и " +
	"«Доступа к проектам», PDP работает в режиме журнала; привязки начнут действовать после перевода workspace " +
	"в режим PDP. Если API групп не включено для workspace (ответ 404), провайдер сообщает об этом ошибкой и не " +
	"удаляет ресурсы из состояния. Ключу нужен scope `iam:read`, `iam:write` или `iam:delete`."

func listGroups(ctx context.Context, c *client.Client, ws string) ([]Group, error) {
	var out struct {
		Groups []Group `json:"groups"`
	}
	if err := c.Do(ctx, "GET", groupsPath(ws), nil, nil, &out); err != nil {
		return nil, err
	}
	return out.Groups, nil
}

func getGroup(ctx context.Context, c *client.Client, ws, id string) (*Group, []GroupMember, error) {
	var out struct {
		Group   Group         `json:"group"`
		Members []GroupMember `json:"members"`
	}
	if err := c.Do(ctx, "GET", groupPath(ws, id), nil, nil, &out); err != nil {
		return nil, nil, err
	}
	return &out.Group, out.Members, nil
}

func listBindings(ctx context.Context, c *client.Client, ws string) ([]AccessBinding, error) {
	var out struct {
		Bindings []AccessBinding `json:"access_bindings"`
	}
	if err := c.Do(ctx, "GET", bindingsPath(ws), nil, nil, &out); err != nil {
		return nil, err
	}
	return out.Bindings, nil
}

// groupsAbsent reports whether the groups API answers 404 for the whole workspace.
func groupsAbsent(ctx context.Context, c *client.Client, ws string) bool {
	return client.IsNotFound(c.Do(ctx, "GET", groupsPath(ws), nil, nil, nil))
}

func errGroupsAbsent(ws string) error {
	return fmt.Errorf("группы и привязки ролей IAM недоступны для workspace %s (ответ 404 на список групп). "+
		"Ресурсы в состоянии не тронуты; повторите, когда API включат для workspace", ws)
}

// explainGroups turns API errors of the groups API into a hint where the reason is known.
func explainGroups(err error) error {
	h, ok := client.AsHTTPError(err)
	if !ok {
		return err
	}
	switch h.StatusCode {
	case 401:
		return fmt.Errorf("%w\nКлюч API не принят. Проверьте key_id и secret_key", err)
	case 403:
		return fmt.Errorf("%w\nНет прав. Группами и привязками на workspace управляют OWNER и COMP-ADM, привязками на "+
			"проект — ещё PROJ-ADM. Ключу нужен scope iam:read (чтение), iam:write (изменения) или iam:delete "+
			"(удаление), и один из проектов ключа должен быть в этом workspace", err)
	}
	return err
}

func explainAccount(err error) error {
	h, ok := client.AsHTTPError(err)
	if !ok {
		return err
	}
	switch h.StatusCode {
	case 401:
		return fmt.Errorf("%w\nКлюч API не принят. Проверьте key_id и secret_key", err)
	case 403:
		return fmt.Errorf("%w\nКлючу нужен scope iam:read (scope «*» не подходит)", err)
	case 404:
		return fmt.Errorf("%w\nЭтот запрос IAM ещё не включён на сервере", err)
	}
	return err
}
