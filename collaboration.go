package main

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const maxCommentLength = 5000

type TaskComment struct {
	ID         int64     `json:"id"`
	TaskID     int64     `json:"task_id"`
	AuthorID   int64     `json:"author_id"`
	AuthorName string    `json:"author_name"`
	Body       string    `json:"body"`
	CreatedAt  time.Time `json:"created_at"`
}

type Notification struct {
	ID        int64      `json:"id"`
	ProjectID int64      `json:"project_id"`
	TaskID    int64      `json:"task_id"`
	ActorID   *int64     `json:"actor_id"`
	ActorName string     `json:"actor_name"`
	Kind      string     `json:"kind"`
	Message   string     `json:"message"`
	CreatedAt time.Time  `json:"created_at"`
	ReadAt    *time.Time `json:"read_at"`
}

type NotificationPage struct {
	UnreadCount int            `json:"unread_count"`
	Items       []Notification `json:"items"`
}

func taskCommentsHandler(w http.ResponseWriter, r *http.Request, user authenticatedUser, projectID int64, taskIDText string) {
	taskID, err := strconv.ParseInt(taskIDText, 10, 64)
	if err != nil || taskID < 1 {
		writeError(w, http.StatusBadRequest, "invalid task ID")
		return
	}
	var exists bool
	if err := database.QueryRow(r.Context(), `
		SELECT EXISTS (
			SELECT 1 FROM tasks
			WHERE id = $1 AND project_id = $2 AND deleted_at IS NULL
		)`, taskID, projectID).Scan(&exists); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load task")
		return
	}
	if !exists {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}

	switch r.Method {
	case http.MethodGet:
		rows, err := database.Query(r.Context(), `
			SELECT task_comments.id, task_comments.task_id, task_comments.author_id,
			       users.display_name, task_comments.body, task_comments.created_at
			FROM task_comments
			JOIN users ON users.id = task_comments.author_id
			WHERE task_comments.task_id = $1 AND task_comments.project_id = $2
			ORDER BY task_comments.created_at, task_comments.id`, taskID, projectID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to list comments")
			return
		}
		defer rows.Close()
		comments := make([]TaskComment, 0)
		for rows.Next() {
			var comment TaskComment
			if err := rows.Scan(&comment.ID, &comment.TaskID, &comment.AuthorID, &comment.AuthorName, &comment.Body, &comment.CreatedAt); err != nil {
				writeError(w, http.StatusInternalServerError, "failed to read comments")
				return
			}
			comments = append(comments, comment)
		}
		if err := rows.Err(); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to read comments")
			return
		}
		writeJSON(w, http.StatusOK, comments)
	case http.MethodPost:
		var request struct {
			Body string `json:"body"`
		}
		if !decodeJSONBody(w, r, &request) {
			return
		}
		request.Body = strings.TrimSpace(request.Body)
		if request.Body == "" || len([]rune(request.Body)) > maxCommentLength {
			writeError(w, http.StatusBadRequest, "comment must contain 1 to 5000 characters")
			return
		}
		tx, err := database.Begin(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to create comment")
			return
		}
		defer tx.Rollback(r.Context())
		var comment TaskComment
		err = tx.QueryRow(r.Context(), `
			INSERT INTO task_comments (task_id, project_id, author_id, body)
			VALUES ($1, $2, $3, $4)
			RETURNING id, task_id, author_id, body, created_at`,
			taskID, projectID, user.ID, request.Body,
		).Scan(&comment.ID, &comment.TaskID, &comment.AuthorID, &comment.Body, &comment.CreatedAt)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to create comment")
			return
		}
		if err := tx.QueryRow(r.Context(), `SELECT display_name FROM users WHERE id = $1`, user.ID).Scan(&comment.AuthorName); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to create comment")
			return
		}
		if _, err := tx.Exec(r.Context(), `
			INSERT INTO notifications (recipient_id, project_id, task_id, actor_id, kind, message)
			SELECT project_members.user_id, $1, $2, $3, 'task_comment', $4 || ' commented on: ' || tasks.title
			FROM project_members
			JOIN tasks ON tasks.id::BIGINT = $2 AND tasks.project_id = $1
			WHERE project_members.project_id = $1 AND project_members.user_id <> $3`,
			projectID, taskID, user.ID, comment.AuthorName); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to create comment")
			return
		}
		if err := tx.Commit(r.Context()); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to create comment")
			return
		}
		writeJSON(w, http.StatusCreated, comment)
		recordAuditEvent(r.Context(), projectID, user.ID, "task", taskID, "commented", map[string]int64{"comment_id": comment.ID})
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func notificationsHandler(w http.ResponseWriter, r *http.Request, user authenticatedUser, notificationIDText string) {
	if notificationIDText == "" {
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		var page NotificationPage
		if err := database.QueryRow(r.Context(), `
			SELECT COUNT(*) FROM notifications
			JOIN project_members ON project_members.project_id = notifications.project_id
				AND project_members.user_id = notifications.recipient_id
			WHERE notifications.recipient_id = $1 AND notifications.read_at IS NULL`, user.ID,
		).Scan(&page.UnreadCount); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to count notifications")
			return
		}
		rows, err := database.Query(r.Context(), `
			SELECT notifications.id, notifications.project_id, notifications.task_id,
			       notifications.actor_id, COALESCE(users.display_name, ''),
			       notifications.kind, notifications.message, notifications.created_at, notifications.read_at
			FROM notifications
			JOIN project_members ON project_members.project_id = notifications.project_id
				AND project_members.user_id = notifications.recipient_id
			LEFT JOIN users ON users.id = notifications.actor_id
			WHERE notifications.recipient_id = $1
			ORDER BY notifications.created_at DESC, notifications.id DESC
			LIMIT 50`, user.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to list notifications")
			return
		}
		defer rows.Close()
		page.Items = make([]Notification, 0)
		for rows.Next() {
			var item Notification
			if err := rows.Scan(&item.ID, &item.ProjectID, &item.TaskID, &item.ActorID, &item.ActorName, &item.Kind, &item.Message, &item.CreatedAt, &item.ReadAt); err != nil {
				writeError(w, http.StatusInternalServerError, "failed to read notifications")
				return
			}
			page.Items = append(page.Items, item)
		}
		if err := rows.Err(); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to read notifications")
			return
		}
		writeJSON(w, http.StatusOK, page)
		return
	}
	if r.Method != http.MethodPost || notificationIDText == "" {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !strings.HasSuffix(r.URL.Path, "/read") {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	idText := strings.TrimSuffix(notificationIDText, "/read")
	id, err := strconv.ParseInt(idText, 10, 64)
	if err != nil || id < 1 {
		writeError(w, http.StatusBadRequest, "invalid notification ID")
		return
	}
	result, err := database.Exec(r.Context(), `
		UPDATE notifications
		SET read_at = COALESCE(read_at, NOW())
		WHERE id = $1 AND recipient_id = $2
			AND EXISTS (
				SELECT 1 FROM project_members
				WHERE project_members.project_id = notifications.project_id
					AND project_members.user_id = $2
			)`, id, user.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to mark notification read")
		return
	}
	if result.RowsAffected() == 0 {
		writeError(w, http.StatusNotFound, "notification not found")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func validateTaskAssignee(r *http.Request, projectID int64, assigneeID *int64) (bool, error) {
	if assigneeID == nil {
		return true, nil
	}
	var isMember bool
	err := database.QueryRow(r.Context(), `
		SELECT EXISTS (
			SELECT 1 FROM project_members
			WHERE project_id = $1 AND user_id = $2
		)`, projectID, *assigneeID).Scan(&isMember)
	return isMember, err
}

func insertTaskAssignmentNotification(ctx context.Context, tx pgx.Tx, projectID, taskID, actorID, assigneeID int64) error {
	if actorID == assigneeID {
		return nil
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO notifications (recipient_id, project_id, task_id, actor_id, kind, message)
		SELECT $1, $2, $3, $4, 'task_assigned', 'You were assigned: ' || title
		FROM tasks WHERE id::BIGINT = $3 AND project_id = $2`,
		assigneeID, projectID, taskID, actorID)
	return err
}
