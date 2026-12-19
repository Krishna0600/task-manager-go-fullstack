package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	projectIDContextKey   contextKey = "project-id"
	projectRoleContextKey contextKey = "project-role"
)

type Project struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	OwnerID   int64     `json:"owner_id"`
	Role      string    `json:"role"`
	CreatedAt time.Time `json:"created_at"`
}

type ProjectMember struct {
	UserID      int64     `json:"user_id"`
	Email       string    `json:"email"`
	DisplayName string    `json:"display_name"`
	Role        string    `json:"role"`
	JoinedAt    time.Time `json:"joined_at"`
}

type ProjectInvitation struct {
	ID        int64     `json:"id"`
	Email     string    `json:"email"`
	Role      string    `json:"role"`
	Token     string    `json:"token,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
	CreatedAt time.Time `json:"created_at"`
}

type AuditEvent struct {
	ID         int64           `json:"id"`
	ActorID    *int64          `json:"actor_id"`
	EntityType string          `json:"entity_type"`
	EntityID   int64           `json:"entity_id"`
	Action     string          `json:"action"`
	Details    json.RawMessage `json:"details"`
	CreatedAt  time.Time       `json:"created_at"`
}

type TaskImport struct {
	Tasks []CreateTaskRequest `json:"tasks"`
}

func apiHandler(w http.ResponseWriter, r *http.Request) {
	user, ok := userFromRequest(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	parts := strings.Split(strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/"), "/"), "/")
	if len(parts) == 1 && parts[0] == "notifications" {
		notificationsHandler(w, r, user, "")
		return
	}
	if len(parts) == 3 && parts[0] == "notifications" && parts[2] == "read" {
		notificationsHandler(w, r, user, parts[1]+"/read")
		return
	}
	if len(parts) == 1 && parts[0] == "projects" {
		projectsCollectionHandler(w, r, user)
		return
	}
	if len(parts) == 3 && parts[0] == "invitations" && parts[2] == "accept" {
		acceptInvitationHandler(w, r, user, parts[1])
		return
	}
	if len(parts) < 3 || parts[0] != "projects" {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	projectID, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || projectID < 1 {
		writeError(w, http.StatusBadRequest, "invalid project ID")
		return
	}
	role, err := projectRole(r.Context(), user.ID, projectID)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load project")
		return
	}
	ctx := context.WithValue(r.Context(), projectIDContextKey, projectID)
	ctx = context.WithValue(ctx, projectRoleContextKey, role)
	r = r.WithContext(ctx)

	switch {
	case len(parts) == 5 && parts[2] == "tasks" && parts[4] == "comments":
		taskCommentsHandler(w, r, user, projectID, parts[3])
	case len(parts) == 3 && parts[2] == "tasks":
		r.URL.Path = "/tasks"
		tasksHandler(w, r)
	case len(parts) == 4 && parts[2] == "tasks":
		if parts[3] == "order" {
			reorderProjectTasksHandler(w, r, user, projectID, role)
			return
		}
		r.URL.Path = "/tasks/" + parts[3]
		taskByIDHandler(w, r)
	case len(parts) == 5 && parts[2] == "tasks" && parts[4] == "restore":
		restoreProjectTaskHandler(w, r, user, projectID, role, parts[3])
	case len(parts) == 5 && parts[2] == "tasks" && parts[4] == "reopen":
		reopenProjectTaskHandler(w, r, user, projectID, role, parts[3])
	case len(parts) == 3 && parts[2] == "members":
		projectMembersHandler(w, r, projectID)
	case len(parts) == 3 && parts[2] == "chat":
		projectChatHandler(w, r, user, projectID)
	case len(parts) == 4 && parts[2] == "members":
		removeProjectMemberHandler(w, r, user, projectID, role, parts[3])
	case len(parts) == 3 && parts[2] == "invitations":
		createProjectInvitationHandler(w, r, user, projectID, role)
	case len(parts) == 3 && parts[2] == "activity":
		projectActivityHandler(w, r, projectID)
	case len(parts) == 3 && parts[2] == "events":
		projectEventsHandler(w, r, user.ID, projectID)
	case len(parts) == 3 && parts[2] == "export":
		exportProjectHandler(w, r, projectID)
	case len(parts) == 3 && parts[2] == "import":
		importProjectHandler(w, r, user, projectID, role)
	default:
		writeError(w, http.StatusNotFound, "not found")
	}
}

func reopenProjectTaskHandler(w http.ResponseWriter, r *http.Request, user authenticatedUser, projectID int64, role, taskIDText string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if role != "owner" {
		writeError(w, http.StatusForbidden, "only the project owner can reopen completed tasks")
		return
	}
	taskID, err := strconv.ParseInt(taskIDText, 10, 64)
	if err != nil || taskID < 1 {
		writeError(w, http.StatusBadRequest, "invalid task ID")
		return
	}
	tx, err := database.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to reopen task")
		return
	}
	defer tx.Rollback(r.Context())
	var status string
	err = tx.QueryRow(r.Context(), `
		SELECT status FROM tasks
		WHERE id = $1 AND project_id = $2 AND deleted_at IS NULL
		FOR UPDATE`, taskID, projectID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load task")
		return
	}
	if status != "done" {
		writeError(w, http.StatusConflict, "only completed tasks can be reopened")
		return
	}
	if _, err := tx.Exec(r.Context(), `
		UPDATE tasks
		SET status = 'todo', completed = FALSE, completed_by = NULL, completed_at = NULL,
		    worker_id = NULL, updated_at = NOW()
		WHERE id = $1 AND project_id = $2`, taskID, projectID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to reopen task")
		return
	}
	details, _ := json.Marshal(map[string]string{"previous_status": "done", "status": "todo"})
	if _, err := tx.Exec(r.Context(), `
		INSERT INTO audit_events (project_id, actor_id, entity_type, entity_id, action, details)
		VALUES ($1, $2, 'task', $3, 'reopened', $4)`, projectID, user.ID, taskID, details); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to record task reopening")
		return
	}
	event, _ := json.Marshal(projectEvent{ProjectID: projectID, EntityType: "task", EntityID: taskID, Action: "reopened"})
	if _, err := tx.Exec(r.Context(), "SELECT pg_notify($1, $2)", projectEventChannel, string(event)); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to publish task update")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to reopen task")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "todo"})
}

func restoreProjectTaskHandler(w http.ResponseWriter, r *http.Request, user authenticatedUser, projectID int64, role, taskIDText string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if role == "viewer" {
		writeError(w, http.StatusForbidden, "project is read-only")
		return
	}
	taskID, err := strconv.Atoi(taskIDText)
	if err != nil || taskID < 1 {
		writeError(w, http.StatusBadRequest, "invalid task ID")
		return
	}
	tx, err := database.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to restore task")
		return
	}
	defer tx.Rollback(r.Context())
	var taskCreator *int64
	var deletedAt *time.Time
	err = tx.QueryRow(r.Context(), `
		SELECT created_by, deleted_at FROM tasks
		WHERE id = $1 AND project_id = $2
		FOR UPDATE`, taskID, projectID).Scan(&taskCreator, &deletedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "deleted task not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load task")
		return
	}
	if taskCreator == nil || *taskCreator != user.ID {
		writeError(w, http.StatusForbidden, "only the task creator can restore this task")
		return
	}
	if deletedAt == nil {
		writeError(w, http.StatusNotFound, "deleted task not found")
		return
	}
	var task Task
	err = tx.QueryRow(r.Context(), `
		UPDATE tasks
		SET deleted_at = NULL, updated_at = NOW()
		WHERE id = $1 AND project_id = $2 AND deleted_at IS NOT NULL
		RETURNING id, title, description, status, priority, due_at, tags, completed, position, created_at, updated_at, assigned_to`,
		taskID, projectID,
	).Scan(&task.ID, &task.Title, &task.Description, &task.Status, &task.Priority, &task.DueAt, &task.Tags, &task.Completed, &task.Position, &task.CreatedAt, &task.UpdatedAt, &task.AssignedTo)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to restore task")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to restore task")
		return
	}
	if task.AssignedTo != nil {
		_ = database.QueryRow(r.Context(), `SELECT display_name FROM users WHERE id = $1`, *task.AssignedTo).Scan(&task.AssigneeName)
	}
	recordAuditEvent(r.Context(), projectID, user.ID, "task", int64(task.ID), "restored", map[string]int{"id": task.ID})
	writeJSON(w, http.StatusOK, task)
}

func reorderProjectTasksHandler(w http.ResponseWriter, r *http.Request, user authenticatedUser, projectID int64, role string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if role == "viewer" {
		writeError(w, http.StatusForbidden, "project is read-only")
		return
	}
	var request struct {
		TaskIDs []int `json:"task_ids"`
	}
	if !decodeJSONBody(w, r, &request) {
		return
	}
	if len(request.TaskIDs) == 0 || len(request.TaskIDs) > 100 {
		writeError(w, http.StatusBadRequest, "task_ids must include between 1 and 100 tasks")
		return
	}
	tx, err := database.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to reorder tasks")
		return
	}
	defer tx.Rollback(r.Context())
	var lockedProjectID int64
	if err := tx.QueryRow(r.Context(), `SELECT id FROM projects WHERE id = $1 FOR UPDATE`, projectID).Scan(&lockedProjectID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to lock project")
		return
	}
	rows, err := tx.Query(r.Context(), `
		SELECT id FROM tasks
		WHERE project_id = $1 AND deleted_at IS NULL
		ORDER BY position, id
		FOR UPDATE`, projectID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to read task order")
		return
	}
	currentOrder := make([]int, 0)
	for rows.Next() {
		var id int
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			writeError(w, http.StatusInternalServerError, "failed to read task order")
			return
		}
		currentOrder = append(currentOrder, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		writeError(w, http.StatusInternalServerError, "failed to read task order")
		return
	}
	rows.Close()

	positions := make([]int, 0, len(request.TaskIDs))
	knownPositions := make(map[int]int, len(currentOrder))
	for position, id := range currentOrder {
		knownPositions[id] = position
	}
	seen := make(map[int]bool, len(request.TaskIDs))
	for _, id := range request.TaskIDs {
		position, exists := knownPositions[id]
		if !exists || seen[id] {
			writeError(w, http.StatusBadRequest, "task_ids contain an invalid or duplicate task")
			return
		}
		seen[id] = true
		positions = append(positions, position)
	}
	sort.Ints(positions)
	for index, id := range request.TaskIDs {
		currentOrder[positions[index]] = id
	}
	for position, id := range currentOrder {
		if _, err := tx.Exec(r.Context(), `UPDATE tasks SET position = $1, updated_at = NOW() WHERE id = $2 AND project_id = $3`, position, id, projectID); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to save task order")
			return
		}
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save task order")
		return
	}
	recordAuditEvent(r.Context(), projectID, user.ID, "task", 0, "reordered", map[string]int{"count": len(request.TaskIDs)})
	writeJSON(w, http.StatusOK, map[string]string{"status": "reordered"})
}

func projectsCollectionHandler(w http.ResponseWriter, r *http.Request, user authenticatedUser) {
	switch r.Method {
	case http.MethodGet:
		rows, err := database.Query(r.Context(), `
			SELECT projects.id, projects.name, projects.owner_id,
			       project_members.role, projects.created_at
			FROM projects
			JOIN project_members ON project_members.project_id = projects.id AND project_members.user_id = $1
			ORDER BY projects.created_at, projects.id`, user.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to list projects")
			return
		}
		defer rows.Close()
		result := make([]Project, 0)
		for rows.Next() {
			var project Project
			if err := rows.Scan(&project.ID, &project.Name, &project.OwnerID, &project.Role, &project.CreatedAt); err != nil {
				writeError(w, http.StatusInternalServerError, "failed to read projects")
				return
			}
			result = append(result, project)
		}
		if err := rows.Err(); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to read projects")
			return
		}
		writeJSON(w, http.StatusOK, result)
	case http.MethodPost:
		var request struct {
			Name string `json:"name"`
		}
		if !decodeJSONBody(w, r, &request) {
			return
		}
		request.Name = strings.TrimSpace(request.Name)
		if request.Name == "" || len([]rune(request.Name)) > 100 {
			writeError(w, http.StatusBadRequest, "project name is required and must be 100 characters or fewer")
			return
		}
		tx, err := database.Begin(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to create project")
			return
		}
		defer tx.Rollback(r.Context())
		var project Project
		err = tx.QueryRow(r.Context(), `
			INSERT INTO projects (name, owner_id)
			VALUES ($1, $2)
			RETURNING id, name, owner_id, created_at`,
			request.Name, user.ID,
		).Scan(&project.ID, &project.Name, &project.OwnerID, &project.CreatedAt)
		if err == nil {
			project.Role = "owner"
			_, err = tx.Exec(r.Context(), `INSERT INTO project_members (project_id, user_id, role) VALUES ($1, $2, 'owner')`, project.ID, user.ID)
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to create project")
			return
		}
		if err := tx.Commit(r.Context()); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to create project")
			return
		}
		writeJSON(w, http.StatusCreated, project)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func projectRole(ctx context.Context, userID, projectID int64) (string, error) {
	var role string
	err := database.QueryRow(ctx, `
		SELECT project_members.role
		FROM projects
		JOIN project_members ON project_members.project_id = projects.id AND project_members.user_id = $2
		WHERE projects.id = $1`,
		projectID, userID).Scan(&role)
	return role, err
}

func projectMembersHandler(w http.ResponseWriter, r *http.Request, projectID int64) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	rows, err := database.Query(r.Context(), `
		SELECT users.id, users.email, users.display_name, project_members.role, project_members.joined_at
		FROM project_members
		JOIN users ON users.id = project_members.user_id
		WHERE project_members.project_id = $1
		ORDER BY CASE project_members.role WHEN 'owner' THEN 0 WHEN 'editor' THEN 1 ELSE 2 END, users.display_name`,
		projectID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list project members")
		return
	}
	defer rows.Close()
	members := make([]ProjectMember, 0)
	for rows.Next() {
		var member ProjectMember
		if err := rows.Scan(&member.UserID, &member.Email, &member.DisplayName, &member.Role, &member.JoinedAt); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to read project members")
			return
		}
		members = append(members, member)
	}
	if err := rows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to read project members")
		return
	}
	writeJSON(w, http.StatusOK, members)
}

func createProjectInvitationHandler(w http.ResponseWriter, r *http.Request, user authenticatedUser, projectID int64, role string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if role != "owner" {
		writeError(w, http.StatusForbidden, "only project owners can invite members")
		return
	}
	var request struct {
		Email string `json:"email"`
		Role  string `json:"role"`
	}
	if !decodeJSONBody(w, r, &request) {
		return
	}
	email, ok := normalizeEmail(request.Email)
	if !ok {
		writeError(w, http.StatusBadRequest, "valid email is required")
		return
	}
	if request.Role != "editor" && request.Role != "viewer" {
		writeError(w, http.StatusBadRequest, "role must be editor or viewer")
		return
	}
	token, err := randomToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create invitation")
		return
	}
	var invitation ProjectInvitation
	err = database.QueryRow(r.Context(), `
		INSERT INTO project_invitations (project_id, email, role, token_hash, invited_by, expires_at)
		VALUES ($1, $2, $3, $4, $5, NOW() + INTERVAL '7 days')
		RETURNING id, email, role, expires_at, created_at`,
		projectID, email, request.Role, hashToken(token), user.ID,
	).Scan(&invitation.ID, &invitation.Email, &invitation.Role, &invitation.ExpiresAt, &invitation.CreatedAt)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create invitation")
		return
	}
	invitation.Token = token
	recordAuditEvent(r.Context(), projectID, user.ID, "invitation", invitation.ID, "created", map[string]string{"email": email, "role": request.Role})
	writeJSON(w, http.StatusCreated, invitation)
}

func acceptInvitationHandler(w http.ResponseWriter, r *http.Request, user authenticatedUser, token string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	tx, err := database.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to accept invitation")
		return
	}
	defer tx.Rollback(r.Context())
	var invitation ProjectInvitation
	var projectID int64
	err = tx.QueryRow(r.Context(), `
		SELECT id, project_id, email, role
		FROM project_invitations
		WHERE token_hash = $1 AND expires_at > NOW() AND accepted_at IS NULL
		FOR UPDATE`, hashToken(token)).Scan(&invitation.ID, &projectID, &invitation.Email, &invitation.Role)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "invitation is invalid or expired")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to read invitation")
		return
	}
	if user.Email != invitation.Email {
		writeError(w, http.StatusForbidden, "invitation was sent to a different email address")
		return
	}
	if _, err := tx.Exec(r.Context(), `
		INSERT INTO project_members (project_id, user_id, role)
		VALUES ($1, $2, $3)
		ON CONFLICT (project_id, user_id) DO UPDATE SET role = EXCLUDED.role
		WHERE project_members.role <> 'owner'`,
		projectID, user.ID, invitation.Role); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to join project")
		return
	}
	if _, err := tx.Exec(r.Context(), `UPDATE project_invitations SET accepted_at = NOW() WHERE id = $1`, invitation.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to accept invitation")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to accept invitation")
		return
	}
	recordAuditEvent(r.Context(), projectID, user.ID, "member", user.ID, "joined", map[string]string{"role": invitation.Role})
	writeJSON(w, http.StatusOK, map[string]string{"status": "joined"})
}

func removeProjectMemberHandler(w http.ResponseWriter, r *http.Request, user authenticatedUser, projectID int64, role, memberIDText string) {
	if r.Method != http.MethodDelete {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if role != "owner" {
		writeError(w, http.StatusForbidden, "only project owners can remove members")
		return
	}
	memberID, err := strconv.ParseInt(memberIDText, 10, 64)
	if err != nil || memberID < 1 {
		writeError(w, http.StatusBadRequest, "invalid member ID")
		return
	}
	if memberID == user.ID {
		writeError(w, http.StatusBadRequest, "project owners cannot remove themselves")
		return
	}
	tx, err := database.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to remove member")
		return
	}
	defer tx.Rollback(r.Context())
	if _, err := tx.Exec(r.Context(), `
		UPDATE tasks SET assigned_to = NULL, updated_at = NOW()
		WHERE project_id = $1 AND assigned_to = $2`, projectID, memberID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to remove member")
		return
	}
	result, err := tx.Exec(r.Context(), `DELETE FROM project_members WHERE project_id = $1 AND user_id = $2 AND role <> 'owner'`, projectID, memberID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to remove member")
		return
	}
	if result.RowsAffected() == 0 {
		writeError(w, http.StatusNotFound, "member not found")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to remove member")
		return
	}
	recordAuditEvent(r.Context(), projectID, user.ID, "member", memberID, "removed", map[string]int64{"user_id": memberID})
	w.WriteHeader(http.StatusNoContent)
}

func projectActivityHandler(w http.ResponseWriter, r *http.Request, projectID int64) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	page, pageSize, valid := parsePage(r)
	if !valid {
		writeError(w, http.StatusBadRequest, "invalid pagination parameters")
		return
	}
	rows, err := database.Query(r.Context(), `
		SELECT id, actor_id, entity_type, entity_id, action, details, created_at
		FROM audit_events
		WHERE project_id = $1
		ORDER BY created_at DESC, id DESC
		LIMIT $2 OFFSET $3`, projectID, pageSize, (page-1)*pageSize)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to read project activity")
		return
	}
	defer rows.Close()
	events := make([]AuditEvent, 0, pageSize)
	for rows.Next() {
		var event AuditEvent
		if err := rows.Scan(&event.ID, &event.ActorID, &event.EntityType, &event.EntityID, &event.Action, &event.Details, &event.CreatedAt); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to read project activity")
			return
		}
		events = append(events, event)
	}
	if err := rows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to read project activity")
		return
	}
	writeJSON(w, http.StatusOK, events)
}

func exportProjectHandler(w http.ResponseWriter, r *http.Request, projectID int64) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	rows, err := database.Query(r.Context(), `
		SELECT id, title, description, status, priority, due_at, tags, completed, created_at, updated_at, assigned_to
		FROM tasks WHERE project_id = $1 AND deleted_at IS NULL
		ORDER BY created_at, id`, projectID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to export project")
		return
	}
	defer rows.Close()
	tasks := make([]CreateTaskRequest, 0)
	for rows.Next() {
		var task Task
		if err := rows.Scan(&task.ID, &task.Title, &task.Description, &task.Status, &task.Priority, &task.DueAt, &task.Tags, &task.Completed, &task.CreatedAt, &task.UpdatedAt, &task.AssignedTo); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to export project")
			return
		}
		var dueAt *string
		if task.DueAt != nil {
			value := task.DueAt.UTC().Format(time.RFC3339)
			dueAt = &value
		}
		tasks = append(tasks, CreateTaskRequest{
			Title: task.Title, Description: task.Description, Status: task.Status,
			Priority: task.Priority, DueAt: dueAt, Tags: task.Tags, AssignedTo: task.AssignedTo,
		})
	}
	if err := rows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to export project")
		return
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="taskmanager-project-%d.json"`, projectID))
	writeJSON(w, http.StatusOK, map[string]any{"version": 1, "exported_at": time.Now().UTC(), "tasks": tasks})
}

func importProjectHandler(w http.ResponseWriter, r *http.Request, user authenticatedUser, projectID int64, role string) {
	if r.Method != http.MethodPost {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if role == "viewer" {
		writeError(w, http.StatusForbidden, "project is read-only")
		return
	}
	var input TaskImport
	if !decodeJSONBody(w, r, &input) {
		return
	}
	if len(input.Tasks) == 0 || len(input.Tasks) > 1000 {
		writeError(w, http.StatusBadRequest, "import must include between 1 and 1000 tasks")
		return
	}
	type normalizedTask struct {
		title, description, status, priority string
		dueAt                                *time.Time
		tags                                 []string
		assignedTo                           *int64
	}
	normalized := make([]normalizedTask, len(input.Tasks))
	for index, task := range input.Tasks {
		title, valid := validTaskTitle(task.Title)
		description, status, dueAt, tags, fieldsValid := normalizeTaskFields(task.Description, task.Status, task.Priority, task.DueAt, task.Tags)
		if !valid || !fieldsValid {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid task at index %d", index))
			return
		}
		isMember, err := validateTaskAssignee(r, projectID, task.AssignedTo)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to validate task assignee")
			return
		}
		if !isMember {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("assignee at index %d must be a project member", index))
			return
		}
		priority := task.Priority
		if priority == "" {
			priority = "normal"
		}
		normalized[index] = normalizedTask{
			title: title, description: description, status: status, priority: priority,
			dueAt: dueAt, tags: tags, assignedTo: task.AssignedTo,
		}
	}
	tx, err := database.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to import tasks")
		return
	}
	defer tx.Rollback(r.Context())
	for _, task := range normalized {
		var taskID int64
		var workerID, completedBy *int64
		var completedAt *time.Time
		if task.status == "in_progress" {
			workerID = &user.ID
		}
		if task.status == "done" {
			completedBy = &user.ID
			now := time.Now().UTC()
			completedAt = &now
		}
		if err := tx.QueryRow(r.Context(), `
			INSERT INTO tasks (title, description, status, priority, due_at, tags, completed, project_id, created_by, assigned_to, worker_id, completed_by, completed_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
			RETURNING id`,
			task.title, task.description, task.status, task.priority, task.dueAt, task.tags, task.status == "done",
			projectID, user.ID, task.assignedTo, workerID, completedBy, completedAt,
		).Scan(&taskID); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to import tasks")
			return
		}
		if task.assignedTo != nil {
			if err := insertTaskAssignmentNotification(r.Context(), tx, projectID, taskID, user.ID, *task.assignedTo); err != nil {
				writeError(w, http.StatusInternalServerError, "failed to import tasks")
				return
			}
		}
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to import tasks")
		return
	}
	recordAuditEvent(r.Context(), projectID, user.ID, "task", 0, "imported", map[string]int{"count": len(normalized)})
	writeJSON(w, http.StatusCreated, map[string]int{"imported": len(normalized)})
}
