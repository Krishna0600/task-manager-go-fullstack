package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"
)

const maxChatMessageLength = 2000

type ProjectChatMessage struct {
	ID         int64     `json:"id"`
	AuthorID   int64     `json:"author_id"`
	AuthorName string    `json:"author_name"`
	Body       string    `json:"body"`
	CreatedAt  time.Time `json:"created_at"`
}

func projectChatHandler(w http.ResponseWriter, r *http.Request, user authenticatedUser, projectID int64) {
	switch r.Method {
	case http.MethodGet:
		listProjectChatMessages(w, r, projectID)
	case http.MethodPost:
		createProjectChatMessage(w, r, user, projectID)
	default:
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func listProjectChatMessages(w http.ResponseWriter, r *http.Request, projectID int64) {
	page, pageSize, valid := parsePage(r)
	if !valid {
		writeError(w, http.StatusBadRequest, "invalid pagination parameters")
		return
	}
	rows, err := database.Query(r.Context(), `
		SELECT project_chat_messages.id, project_chat_messages.author_id, users.display_name,
		       project_chat_messages.body, project_chat_messages.created_at
		FROM project_chat_messages
		JOIN users ON users.id = project_chat_messages.author_id
		WHERE project_chat_messages.project_id = $1
		ORDER BY project_chat_messages.created_at DESC, project_chat_messages.id DESC
		LIMIT $2 OFFSET $3`, projectID, pageSize, (page-1)*pageSize)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to read project chat")
		return
	}
	defer rows.Close()
	messages := make([]ProjectChatMessage, 0, pageSize)
	for rows.Next() {
		var message ProjectChatMessage
		if err := rows.Scan(&message.ID, &message.AuthorID, &message.AuthorName, &message.Body, &message.CreatedAt); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to read project chat")
			return
		}
		messages = append(messages, message)
	}
	if err := rows.Err(); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to read project chat")
		return
	}
	writeJSON(w, http.StatusOK, messages)
}

func createProjectChatMessage(w http.ResponseWriter, r *http.Request, user authenticatedUser, projectID int64) {
	var request struct {
		Body string `json:"body"`
	}
	if !decodeJSONBody(w, r, &request) {
		return
	}
	request.Body = strings.TrimSpace(request.Body)
	if request.Body == "" || len([]rune(request.Body)) > maxChatMessageLength {
		writeError(w, http.StatusBadRequest, "message is required and must be 2000 characters or fewer")
		return
	}

	tx, err := database.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to send chat message")
		return
	}
	defer tx.Rollback(r.Context())

	var message ProjectChatMessage
	err = tx.QueryRow(r.Context(), `
		INSERT INTO project_chat_messages (project_id, author_id, body)
		VALUES ($1, $2, $3)
		RETURNING id, author_id, body, created_at`, projectID, user.ID, request.Body,
	).Scan(&message.ID, &message.AuthorID, &message.Body, &message.CreatedAt)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to send chat message")
		return
	}
	if err := tx.QueryRow(r.Context(), `SELECT display_name FROM users WHERE id = $1`, user.ID).Scan(&message.AuthorName); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load chat author")
		return
	}
	event, err := json.Marshal(projectEvent{
		ProjectID: projectID, EntityType: "chat_message", EntityID: message.ID, Action: "created",
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to publish chat message")
		return
	}
	if _, err := tx.Exec(r.Context(), "SELECT pg_notify($1, $2)", projectEventChannel, string(event)); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to publish chat message")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to send chat message")
		return
	}
	writeJSON(w, http.StatusCreated, message)
}
