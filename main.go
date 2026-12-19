package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
)

const maxRequestBodyBytes = 1 << 20
const maxTaskTitleLength = 200

type HealthResponse struct {
	Status  string `json:"status"`
	Message string `json:"message"`
}
type Task struct {
	ID            int        `json:"id"`
	Title         string     `json:"title"`
	Description   string     `json:"description"`
	Status        string     `json:"status"`
	Priority      string     `json:"priority"`
	DueAt         *time.Time `json:"due_at"`
	Tags          []string   `json:"tags"`
	Position      int64      `json:"position"`
	AssignedTo    *int64     `json:"assigned_to"`
	AssigneeName  string     `json:"assignee_name"`
	CreatedBy     *int64     `json:"created_by"`
	CreatorName   string     `json:"creator_name"`
	WorkerID      *int64     `json:"worker_id"`
	WorkerName    string     `json:"worker_name"`
	CompletedBy   *int64     `json:"completed_by"`
	CompleterName string     `json:"completer_name"`
	CompletedAt   *time.Time `json:"completed_at"`
	Completed     bool       `json:"completed"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
}
type TaskPage struct {
	Items           []Task `json:"items"`
	Total           int    `json:"total"`
	CompletedCount  int    `json:"completed_count"`
	RemainingCount  int    `json:"remaining_count"`
	InProgressCount int    `json:"in_progress_count"`
	Page            int    `json:"page"`
	PageSize        int    `json:"page_size"`
}
type CreateTaskRequest struct {
	Title       string   `json:"title"`
	Description string   `json:"description"`
	Status      string   `json:"status"`
	Priority    string   `json:"priority"`
	DueAt       *string  `json:"due_at"`
	Tags        []string `json:"tags"`
	AssignedTo  *int64   `json:"assigned_to"`
}
type UpdateTaskRequest struct {
	Title       *string         `json:"title"`
	Description *string         `json:"description"`
	Status      *string         `json:"status"`
	Priority    *string         `json:"priority"`
	DueAt       *string         `json:"due_at"`
	Tags        *[]string       `json:"tags"`
	Completed   *bool           `json:"completed"`
	AssignedTo  json.RawMessage `json:"assigned_to"`
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, destination any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return false
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		writeError(w, http.StatusBadRequest, "invalid JSON body")
		return false
	}
	return true
}

func validTaskTitle(title string) (string, bool) {
	title = strings.TrimSpace(title)
	return title, title != "" && len([]rune(title)) <= maxTaskTitleLength
}

func normalizeTaskFields(description, status, priority string, dueAt *string, tags []string) (string, string, *time.Time, []string, bool) {
	description = strings.TrimSpace(description)
	if len([]rune(description)) > 5000 {
		return "", "", nil, nil, false
	}
	if status == "" {
		status = "todo"
	}
	if status != "todo" && status != "in_progress" && status != "done" {
		return "", "", nil, nil, false
	}
	if priority == "" {
		priority = "normal"
	}
	if priority != "low" && priority != "normal" && priority != "high" && priority != "urgent" {
		return "", "", nil, nil, false
	}
	var parsedDueAt *time.Time
	if dueAt != nil && strings.TrimSpace(*dueAt) != "" {
		value, err := time.Parse(time.RFC3339, strings.TrimSpace(*dueAt))
		if err != nil {
			return "", "", nil, nil, false
		}
		parsedDueAt = &value
	}
	if len(tags) > 10 {
		return "", "", nil, nil, false
	}
	normalizedTags := make([]string, 0, len(tags))
	seen := make(map[string]bool, len(tags))
	for _, tag := range tags {
		tag = strings.TrimSpace(tag)
		if tag == "" || len([]rune(tag)) > 40 {
			return "", "", nil, nil, false
		}
		key := strings.ToLower(tag)
		if !seen[key] {
			seen[key] = true
			normalizedTags = append(normalizedTags, tag)
		}
	}
	return description, status, parsedDueAt, normalizedTags, true
}

func healthHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	writeJSON(w, http.StatusOK, HealthResponse{Status: "ok", Message: "Task manager API is running"})
}

func readinessHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := database.Ping(ctx); err != nil {
		writeError(w, http.StatusServiceUnavailable, "database unavailable")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

func tasksHandler(w http.ResponseWriter, r *http.Request) {
	user, ok := userFromRequest(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	switch r.Method {
	case http.MethodGet:
		search := strings.TrimSpace(r.URL.Query().Get("search"))
		orderBy := "position ASC, id ASC"
		sort := r.URL.Query().Get("sort")
		switch sort {
		case "newest":
			orderBy = "created_at DESC, id DESC"
		case "title":
			orderBy = "title ASC, id ASC"
		case "priority":
			orderBy = "CASE priority WHEN 'urgent' THEN 0 WHEN 'high' THEN 1 WHEN 'normal' THEN 2 ELSE 3 END, created_at DESC"
		case "due":
			orderBy = "due_at ASC NULLS LAST, created_at DESC"
		case "", "oldest":
			orderBy = "created_at ASC, id ASC"
		case "manual":
			orderBy = "position ASC, id ASC"
		default:
			writeError(w, http.StatusBadRequest, "invalid sort")
			return
		}
		page, pageSize, validPage := parsePage(r)
		if !validPage {
			writeError(w, http.StatusBadRequest, "page must be positive and page_size must be between 1 and 100")
			return
		}
		status := r.URL.Query().Get("status")
		if status != "" && status != "todo" && status != "in_progress" && status != "done" {
			writeError(w, http.StatusBadRequest, "invalid status")
			return
		}
		projectID, err := projectIDForRequest(r, user.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to load task workspace")
			return
		}
		where := ` WHERE project_id = $1 AND deleted_at IS NULL`
		args := []any{projectID}
		if search != "" {
			if len([]rune(search)) > maxTaskTitleLength {
				writeError(w, http.StatusBadRequest, "search is too long")
				return
			}
			where += ` AND (search_vector @@ plainto_tsquery('english', $2) OR title ILIKE $2)`
			args = append(args, "%"+search+"%")
		}
		if status != "" {
			where += fmt.Sprintf(" AND status = $%d", len(args)+1)
			args = append(args, status)
		}
		var total int
		if err := database.QueryRow(r.Context(), "SELECT COUNT(*) FROM tasks"+where, args...).Scan(&total); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to count tasks")
			return
		}
		var completedCount, remainingCount, inProgressCount int
		if err := database.QueryRow(r.Context(), `
			SELECT COUNT(*) FILTER (WHERE status = 'done'),
			       COUNT(*) FILTER (WHERE status <> 'done'),
			       COUNT(*) FILTER (WHERE status = 'in_progress')
			FROM tasks
			WHERE project_id = $1 AND deleted_at IS NULL`, projectID,
		).Scan(&completedCount, &remainingCount, &inProgressCount); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to calculate task statistics")
			return
		}
		query := `SELECT tasks.id, tasks.title, tasks.description, tasks.status, tasks.priority, tasks.due_at,
			tasks.tags, tasks.completed, tasks.position, tasks.created_at, tasks.updated_at,
			tasks.assigned_to, COALESCE(assignee.display_name, ''), tasks.created_by, COALESCE(creator.display_name, ''),
			tasks.worker_id, COALESCE(worker.display_name, ''), tasks.completed_by, COALESCE(completer.display_name, ''),
			tasks.completed_at
			FROM tasks
			LEFT JOIN users assignee ON assignee.id = tasks.assigned_to
			LEFT JOIN users creator ON creator.id = tasks.created_by
			LEFT JOIN users worker ON worker.id = tasks.worker_id
			LEFT JOIN users completer ON completer.id = tasks.completed_by` +
			where + " ORDER BY " + orderBy + fmt.Sprintf(" LIMIT $%d OFFSET $%d", len(args)+1, len(args)+2)
		pagedArgs := append(append([]any{}, args...), pageSize, (page-1)*pageSize)
		rows, err := database.Query(r.Context(), query, pagedArgs...)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to fetch tasks")
			return
		}
		defer rows.Close()
		result := make([]Task, 0, pageSize)
		for rows.Next() {
			var task Task
			if err := rows.Scan(&task.ID, &task.Title, &task.Description, &task.Status, &task.Priority, &task.DueAt,
				&task.Tags, &task.Completed, &task.Position, &task.CreatedAt, &task.UpdatedAt, &task.AssignedTo,
				&task.AssigneeName, &task.CreatedBy, &task.CreatorName, &task.WorkerID, &task.WorkerName,
				&task.CompletedBy, &task.CompleterName, &task.CompletedAt); err != nil {
				writeError(w, http.StatusInternalServerError, "failed to read task")
				return
			}
			result = append(result, task)
		}
		if err := rows.Err(); err != nil {
			writeError(w, http.StatusInternalServerError, "failed while reading tasks")
			return
		}
		writeJSON(w, http.StatusOK, TaskPage{
			Items: result, Total: total, CompletedCount: completedCount, RemainingCount: remainingCount,
			InProgressCount: inProgressCount, Page: page, PageSize: pageSize,
		})
	case http.MethodPost:
		var request CreateTaskRequest
		if !decodeJSONBody(w, r, &request) {
			return
		}
		title, valid := validTaskTitle(request.Title)
		if !valid {
			writeError(w, http.StatusBadRequest, "title is required and must be 200 characters or fewer")
			return
		}
		projectID, err := projectIDForRequest(r, user.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to load task workspace")
			return
		}
		description, status, dueAt, tags, valid := normalizeTaskFields(request.Description, request.Status, request.Priority, request.DueAt, request.Tags)
		if !valid {
			writeError(w, http.StatusBadRequest, "invalid task fields")
			return
		}
		if !canWriteProject(r) {
			writeError(w, http.StatusForbidden, "project is read-only")
			return
		}
		isMember, err := validateTaskAssignee(r, projectID, request.AssignedTo)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to validate task assignee")
			return
		}
		if !isMember {
			writeError(w, http.StatusBadRequest, "assignee must be a project member")
			return
		}
		priority := request.Priority
		if priority == "" {
			priority = "normal"
		}
		completed := status == "done"
		var workerID, completedBy *int64
		var completedAt *time.Time
		if status == "in_progress" {
			workerID = &user.ID
		}
		if completed {
			completedBy = &user.ID
			now := time.Now().UTC()
			completedAt = &now
		}
		var task Task
		tx, err := database.Begin(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to create task")
			return
		}
		defer tx.Rollback(r.Context())
		err = tx.QueryRow(r.Context(), `
			INSERT INTO tasks (title, description, status, priority, due_at, tags, completed, project_id, created_by, assigned_to, worker_id, completed_by, completed_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
			RETURNING id, title, description, status, priority, due_at, tags, completed, id, created_at, updated_at,
				assigned_to, created_by, worker_id, completed_by, completed_at`,
			title, description, status, priority, dueAt, tags, completed, projectID, user.ID, request.AssignedTo,
			workerID, completedBy, completedAt,
		).Scan(&task.ID, &task.Title, &task.Description, &task.Status, &task.Priority, &task.DueAt, &task.Tags,
			&task.Completed, &task.Position, &task.CreatedAt, &task.UpdatedAt, &task.AssignedTo, &task.CreatedBy,
			&task.WorkerID, &task.CompletedBy, &task.CompletedAt)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to create task")
			return
		}
		if task.AssignedTo != nil {
			if err := insertTaskAssignmentNotification(r.Context(), tx, projectID, int64(task.ID), user.ID, *task.AssignedTo); err != nil {
				writeError(w, http.StatusInternalServerError, "failed to create task")
				return
			}
		}
		if err := tx.Commit(r.Context()); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to create task")
			return
		}
		if task.AssignedTo != nil {
			_ = database.QueryRow(r.Context(), `SELECT display_name FROM users WHERE id = $1`, *task.AssignedTo).Scan(&task.AssigneeName)
		}
		task.CreatorName = taskName(r.Context(), task.CreatedBy)
		task.WorkerName = taskName(r.Context(), task.WorkerID)
		task.CompleterName = taskName(r.Context(), task.CompletedBy)
		writeJSON(w, http.StatusCreated, task)
		recordAuditEvent(r.Context(), projectID, user.ID, "task", int64(task.ID), "created", map[string]string{"title": task.Title})
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func taskByIDHandler(w http.ResponseWriter, r *http.Request) {
	user, ok := userFromRequest(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/tasks/") {
		writeError(w, http.StatusBadRequest, "invalid task ID")
		return
	}
	idText := strings.TrimPrefix(r.URL.Path, "/tasks/")
	if idText == "" || strings.Contains(idText, "/") {
		writeError(w, http.StatusBadRequest, "invalid task ID")
		return
	}
	taskID, err := strconv.Atoi(idText)
	if err != nil || taskID < 1 {
		writeError(w, http.StatusBadRequest, "invalid task ID")
		return
	}
	projectID, err := projectIDForRequest(r, user.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load task workspace")
		return
	}
	switch r.Method {
	case http.MethodPut:
		if !canWriteProject(r) {
			writeError(w, http.StatusForbidden, "project is read-only")
			return
		}
		var request UpdateTaskRequest
		if !decodeJSONBody(w, r, &request) {
			return
		}
		if request.Title == nil && request.Description == nil && request.Status == nil && request.Priority == nil && request.DueAt == nil && request.Tags == nil && request.Completed == nil && len(request.AssignedTo) == 0 {
			writeError(w, http.StatusBadRequest, "at least one task field is required")
			return
		}
		var assigneeID *int64
		assignmentChanged := len(request.AssignedTo) > 0
		if assignmentChanged && string(request.AssignedTo) != "null" {
			var parsedID int64
			if err := json.Unmarshal(request.AssignedTo, &parsedID); err != nil || parsedID < 1 {
				writeError(w, http.StatusBadRequest, "assigned_to must be a project member ID or null")
				return
			}
			assigneeID = &parsedID
			isMember, err := validateTaskAssignee(r, projectID, assigneeID)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "failed to validate task assignee")
				return
			}
			if !isMember {
				writeError(w, http.StatusBadRequest, "assignee must be a project member")
				return
			}
		}
		if request.Title != nil {
			title, valid := validTaskTitle(*request.Title)
			if !valid {
				writeError(w, http.StatusBadRequest, "title is required and must be 200 characters or fewer")
				return
			}
			request.Title = &title
		}
		if request.Description != nil && len([]rune(strings.TrimSpace(*request.Description))) > 5000 {
			writeError(w, http.StatusBadRequest, "description is too long")
			return
		}
		if request.Status != nil && *request.Status != "todo" && *request.Status != "in_progress" && *request.Status != "done" {
			writeError(w, http.StatusBadRequest, "invalid status")
			return
		}
		if request.Priority != nil && *request.Priority != "low" && *request.Priority != "normal" && *request.Priority != "high" && *request.Priority != "urgent" {
			writeError(w, http.StatusBadRequest, "invalid priority")
			return
		}
		var dueAt *time.Time
		if request.DueAt != nil && strings.TrimSpace(*request.DueAt) != "" {
			parsed, err := time.Parse(time.RFC3339, strings.TrimSpace(*request.DueAt))
			if err != nil {
				writeError(w, http.StatusBadRequest, "due_at must be an RFC3339 timestamp")
				return
			}
			dueAt = &parsed
		}
		var tags *[]string
		if request.Tags != nil {
			_, _, _, normalized, valid := normalizeTaskFields("", "todo", "normal", nil, *request.Tags)
			if !valid {
				writeError(w, http.StatusBadRequest, "invalid tags")
				return
			}
			tags = &normalized
		}
		var description *string
		if request.Description != nil {
			value := strings.TrimSpace(*request.Description)
			description = &value
		}
		var dueAtValue any
		if request.DueAt != nil {
			dueAtValue = dueAt
			if strings.TrimSpace(*request.DueAt) == "" {
				dueAtValue = nil
			}
		}
		var completed *bool = request.Completed
		if request.Status != nil {
			value := *request.Status == "done"
			completed = &value
		}
		tx, err := database.Begin(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to update task")
			return
		}
		defer tx.Rollback(r.Context())
		var currentStatus string
		var previousAssignee *int64
		var taskCreator *int64
		err = tx.QueryRow(r.Context(), `
			SELECT status, assigned_to, created_by FROM tasks
			WHERE id = $1 AND project_id = $2 AND deleted_at IS NULL
			FOR UPDATE`, taskID, projectID).Scan(&currentStatus, &previousAssignee, &taskCreator)
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "task not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to load task")
			return
		}
		isCreator := taskCreator != nil && *taskCreator == user.ID
		isAssignee := previousAssignee != nil && *previousAssignee == user.ID
		hasDetailsChange := request.Title != nil || request.Description != nil || request.Priority != nil ||
			request.DueAt != nil || request.Tags != nil || assignmentChanged
		hasStatusChange := request.Status != nil || request.Completed != nil
		if currentStatus == "done" {
			writeError(w, http.StatusConflict, "completed tasks are locked; the project owner must reopen the task first")
			return
		}
		if !isCreator && (hasDetailsChange || !isAssignee || !hasStatusChange) {
			writeError(w, http.StatusForbidden, "only the task creator can edit task details or assignment; assignees may change status")
			return
		}
		var task Task
		err = tx.QueryRow(r.Context(), `
			UPDATE tasks
			SET title = COALESCE($1, title),
			    description = COALESCE($2, description),
			    status = COALESCE($3, CASE WHEN $4::BOOLEAN IS TRUE THEN 'done' WHEN $4::BOOLEAN IS FALSE THEN 'todo' ELSE status END),
			    priority = COALESCE($5, priority),
			    due_at = CASE WHEN $6::BOOLEAN IS NULL THEN due_at ELSE $7::TIMESTAMPTZ END,
			    tags = COALESCE($8, tags),
			    completed = COALESCE($4, completed),
			    assigned_to = CASE WHEN $11::BOOLEAN THEN $12::BIGINT ELSE assigned_to END,
			    worker_id = CASE
			        WHEN COALESCE($3, CASE WHEN $4::BOOLEAN IS TRUE THEN 'done' WHEN $4::BOOLEAN IS FALSE THEN 'todo' ELSE status END) = 'in_progress'
			             AND status <> 'in_progress' THEN $13
			        WHEN COALESCE($3, CASE WHEN $4::BOOLEAN IS TRUE THEN 'done' WHEN $4::BOOLEAN IS FALSE THEN 'todo' ELSE status END) = 'todo' THEN NULL
			        ELSE worker_id
			    END,
			    completed_by = CASE WHEN COALESCE($3, CASE WHEN $4::BOOLEAN IS TRUE THEN 'done' WHEN $4::BOOLEAN IS FALSE THEN 'todo' ELSE status END) = 'done' THEN $13 ELSE NULL END,
			    completed_at = CASE WHEN COALESCE($3, CASE WHEN $4::BOOLEAN IS TRUE THEN 'done' WHEN $4::BOOLEAN IS FALSE THEN 'todo' ELSE status END) = 'done' THEN NOW() ELSE NULL END,
			    updated_at = NOW()
			WHERE id = $9 AND project_id = $10 AND deleted_at IS NULL
			RETURNING id, title, description, status, priority, due_at, tags, completed, position, created_at, updated_at,
				assigned_to, created_by, worker_id, completed_by, completed_at`,
			request.Title, description, request.Status, completed, request.Priority,
			nilIfNoDueAt(request.DueAt), dueAtValue, tags, taskID, projectID, assignmentChanged, assigneeID, user.ID,
		).Scan(&task.ID, &task.Title, &task.Description, &task.Status, &task.Priority, &task.DueAt, &task.Tags,
			&task.Completed, &task.Position, &task.CreatedAt, &task.UpdatedAt, &task.AssignedTo, &task.CreatedBy,
			&task.WorkerID, &task.CompletedBy, &task.CompletedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "task not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to update task")
			return
		}
		assignmentChangedToMember := assignmentChanged && task.AssignedTo != nil &&
			(previousAssignee == nil || *previousAssignee != *task.AssignedTo)
		if assignmentChangedToMember {
			if err := insertTaskAssignmentNotification(r.Context(), tx, projectID, int64(task.ID), user.ID, *task.AssignedTo); err != nil {
				writeError(w, http.StatusInternalServerError, "failed to update task")
				return
			}
		}
		if err := tx.Commit(r.Context()); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to update task")
			return
		}
		if task.AssignedTo != nil {
			_ = database.QueryRow(r.Context(), `SELECT display_name FROM users WHERE id = $1`, *task.AssignedTo).Scan(&task.AssigneeName)
		}
		task.CreatorName = taskName(r.Context(), task.CreatedBy)
		task.WorkerName = taskName(r.Context(), task.WorkerID)
		task.CompleterName = taskName(r.Context(), task.CompletedBy)
		writeJSON(w, http.StatusOK, task)
		action := "updated"
		if task.Status == "done" {
			action = "completed"
		}
		recordAuditEvent(r.Context(), projectID, user.ID, "task", int64(task.ID), action, map[string]any{"status": task.Status, "priority": task.Priority})
	case http.MethodDelete:
		if !canWriteProject(r) {
			writeError(w, http.StatusForbidden, "project is read-only")
			return
		}
		tx, err := database.Begin(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to delete task")
			return
		}
		defer tx.Rollback(r.Context())
		var taskCreator *int64
		err = tx.QueryRow(r.Context(), `
			SELECT created_by FROM tasks
			WHERE id = $1 AND project_id = $2 AND deleted_at IS NULL
			FOR UPDATE`, taskID, projectID).Scan(&taskCreator)
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "task not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to load task")
			return
		}
		if taskCreator == nil || *taskCreator != user.ID {
			writeError(w, http.StatusForbidden, "only the task creator can delete this task")
			return
		}
		_, err = tx.Exec(r.Context(), `UPDATE tasks SET deleted_at = NOW(), updated_at = NOW() WHERE id = $1 AND project_id = $2 AND deleted_at IS NULL`, taskID, projectID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to delete task")
			return
		}
		if err := tx.Commit(r.Context()); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to delete task")
			return
		}
		w.WriteHeader(http.StatusNoContent)
		recordAuditEvent(r.Context(), projectID, user.ID, "task", int64(taskID), "deleted", map[string]int{"id": taskID})
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func defaultProjectID(ctx context.Context, userID int64) (int64, error) {
	var projectID int64
	err := database.QueryRow(ctx, `
		SELECT projects.id
		FROM projects
		JOIN project_members ON project_members.project_id = projects.id AND project_members.user_id = $1
		ORDER BY (projects.name = 'My tasks') DESC, projects.created_at ASC
		LIMIT 1`, userID).Scan(&projectID)
	return projectID, err
}

func projectIDForRequest(r *http.Request, userID int64) (int64, error) {
	projectID, ok := r.Context().Value(projectIDContextKey).(int64)
	if ok {
		return projectID, nil
	}
	return defaultProjectID(r.Context(), userID)
}

func canWriteProject(r *http.Request) bool {
	role, ok := r.Context().Value(projectRoleContextKey).(string)
	return !ok || role == "owner" || role == "editor"
}

func parsePage(r *http.Request) (int, int, bool) {
	page := 1
	pageSize := 50
	if value := r.URL.Query().Get("page"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 1 {
			return 0, 0, false
		}
		page = parsed
	}
	if value := r.URL.Query().Get("page_size"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 1 || parsed > 100 {
			return 0, 0, false
		}
		pageSize = parsed
	}
	return page, pageSize, true
}

func nilIfNoDueAt(value *string) any {
	if value == nil {
		return nil
	}
	return true
}

func taskName(ctx context.Context, userID *int64) string {
	if userID == nil {
		return ""
	}
	var name string
	_ = database.QueryRow(ctx, `SELECT display_name FROM users WHERE id = $1`, *userID).Scan(&name)
	return name
}

func recordAuditEvent(ctx context.Context, projectID, actorID int64, entityType string, entityID int64, action string, details any) {
	payload, err := json.Marshal(details)
	if err != nil {
		slog.Error("failed to encode audit event", "error", err, "project_id", projectID)
		return
	}
	_, err = database.Exec(ctx, `
		INSERT INTO audit_events (project_id, actor_id, entity_type, entity_id, action, details)
		VALUES ($1, $2, $3, $4, $5, $6)`,
		projectID, actorID, entityType, entityID, action, payload,
	)
	if err != nil {
		slog.Error("failed to record audit event", "error", err, "project_id", projectID)
		return
	}
	event, err := json.Marshal(projectEvent{ProjectID: projectID, EntityType: entityType, EntityID: entityID, Action: action})
	if err != nil {
		slog.Error("failed to encode project event", "error", err, "project_id", projectID)
		return
	}
	if _, err := database.Exec(ctx, "SELECT pg_notify($1, $2)", projectEventChannel, string(event)); err != nil {
		slog.Error("failed to publish project event", "error", err, "project_id", projectID)
	}
}

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	var err error
	database, err = connectDatabase()
	if err != nil {
		slog.Error("database connection failed", "error", err)
		os.Exit(1)
	}
	defer database.Close()
	if err := migrateDatabase(context.Background()); err != nil {
		slog.Error("database migration failed", "error", err)
		return
	}
	shutdownTracing, tracingEnabled, err := configureTracing(context.Background())
	if err != nil {
		slog.Error("failed to configure tracing", "error", err)
		return
	}
	if tracingEnabled {
		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if err := shutdownTracing(ctx); err != nil {
				slog.Error("failed to shut down tracing", "error", err)
			}
		}()
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/health", healthHandler)
	mux.HandleFunc("/readyz", readinessHandler)
	mux.HandleFunc("/metrics", metricsHandler)
	mux.HandleFunc("/api/auth/", authHandler)
	mux.Handle("/api/", requireAuthentication(http.HandlerFunc(apiHandler)))
	mux.Handle("/tasks", requireAuthentication(http.HandlerFunc(tasksHandler)))
	mux.Handle("/tasks/", requireAuthentication(http.HandlerFunc(taskByIDHandler)))
	mux.Handle("/", http.FileServer(http.Dir("./frontend")))

	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	portNumber, err := strconv.Atoi(port)
	if err != nil || portNumber < 1 || portNumber > 65535 {
		slog.Error("invalid port", "port", port)
		return
	}
	server := &http.Server{
		Addr:              ":" + port,
		Handler:           otelhttp.NewHandler(observabilityMiddleware(mux), "taskmanager.server"),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	serverErrors := make(chan error, 1)
	shutdownContext, stopSignals := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stopSignals()
	startProjectEventListener(shutdownContext)
	go func() {
		serverErrors <- server.ListenAndServe()
	}()
	slog.Info("server started", "address", server.Addr)
	select {
	case err := <-serverErrors:
		if err != nil && err != http.ErrServerClosed {
			slog.Error("server failed", "error", err)
		}
	case <-shutdownContext.Done():
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(ctx); err != nil {
			slog.Error("graceful shutdown failed", "error", err)
		}
	}
}
