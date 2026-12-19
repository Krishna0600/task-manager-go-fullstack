package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProjectChatRequiresProjectMembership(t *testing.T) {
	setupTestDatabase(t)
	var projectID int64
	if err := database.QueryRow(context.Background(), `SELECT id FROM projects WHERE owner_id = $1`, testUserID).Scan(&projectID); err != nil {
		t.Fatalf("failed to load test project: %v", err)
	}
	var outsiderID int64
	if err := database.QueryRow(context.Background(), `
		INSERT INTO users (email, password_hash, display_name)
		VALUES ('chat-outsider@example.com', 'test-hash', 'Chat Outsider') RETURNING id`).Scan(&outsiderID); err != nil {
		t.Fatalf("failed to create outsider: %v", err)
	}
	path := fmt.Sprintf("/api/projects/%d/chat", projectID)

	for _, test := range []struct {
		name   string
		method string
		body   string
	}{
		{name: "history", method: http.MethodGet},
		{name: "send", method: http.MethodPost, body: `{"body":"not allowed"}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := httptest.NewRecorder()
			apiHandler(response, userTestRequest(test.method, path, test.body, authenticatedUser{ID: outsiderID}))
			if response.Code != http.StatusNotFound {
				t.Fatalf("expected unauthorized project to return %d, got %d: %s", http.StatusNotFound, response.Code, response.Body)
			}
		})
	}

	var viewerID int64
	if err := database.QueryRow(context.Background(), `
		INSERT INTO users (email, password_hash, display_name)
		VALUES ('chat-viewer@example.com', 'test-hash', 'Chat Viewer') RETURNING id`).Scan(&viewerID); err != nil {
		t.Fatalf("failed to create viewer: %v", err)
	}
	if _, err := database.Exec(context.Background(), `
		INSERT INTO project_members (project_id, user_id, role) VALUES ($1, $2, 'viewer')`, projectID, viewerID); err != nil {
		t.Fatalf("failed to add viewer: %v", err)
	}
	response := httptest.NewRecorder()
	apiHandler(response, userTestRequest(http.MethodPost, path, `{"body":"viewer message"}`, authenticatedUser{ID: viewerID}))
	if response.Code != http.StatusCreated {
		t.Fatalf("expected project member to send a message, got %d: %s", response.Code, response.Body)
	}
}

func TestProjectChatPersistsOrdersAndIsolatesProjects(t *testing.T) {
	setupTestDatabase(t)
	var projectID int64
	if err := database.QueryRow(context.Background(), `SELECT id FROM projects WHERE owner_id = $1`, testUserID).Scan(&projectID); err != nil {
		t.Fatalf("failed to load test project: %v", err)
	}
	var otherProjectID int64
	if err := database.QueryRow(context.Background(), `
		INSERT INTO projects (name, owner_id) VALUES ('Other project', $1) RETURNING id`, testUserID).Scan(&otherProjectID); err != nil {
		t.Fatalf("failed to create second project: %v", err)
	}
	if _, err := database.Exec(context.Background(), `
		INSERT INTO project_members (project_id, user_id, role) VALUES ($1, $2, 'owner')`, otherProjectID, testUserID); err != nil {
		t.Fatalf("failed to join second project: %v", err)
	}

	for _, entry := range []struct {
		projectID int64
		body      string
	}{
		{projectID, "first message"},
		{otherProjectID, "private to another project"},
		{projectID, "second message"},
	} {
		response := httptest.NewRecorder()
		path := fmt.Sprintf("/api/projects/%d/chat", entry.projectID)
		apiHandler(response, authenticatedTestRequest(http.MethodPost, path, fmt.Sprintf(`{"body":%q}`, entry.body)))
		if response.Code != http.StatusCreated {
			t.Fatalf("expected message creation status %d, got %d: %s", http.StatusCreated, response.Code, response.Body)
		}
	}

	path := fmt.Sprintf("/api/projects/%d/chat?page=1&page_size=2", projectID)
	response := httptest.NewRecorder()
	apiHandler(response, authenticatedTestRequest(http.MethodGet, path, ""))
	if response.Code != http.StatusOK {
		t.Fatalf("expected history status %d, got %d: %s", http.StatusOK, response.Code, response.Body)
	}
	var messages []ProjectChatMessage
	if err := json.NewDecoder(response.Body).Decode(&messages); err != nil {
		t.Fatalf("failed to decode chat history: %v", err)
	}
	if len(messages) != 2 || messages[0].Body != "second message" || messages[1].Body != "first message" {
		t.Fatalf("expected newest-first project history, got %+v", messages)
	}
	if messages[0].AuthorID != testUserID || messages[0].AuthorName != "Test User" || messages[0].CreatedAt.IsZero() {
		t.Fatalf("message is missing author or timestamp: %+v", messages[0])
	}
	if messages[0].ID <= messages[1].ID {
		t.Fatalf("expected message IDs to follow creation order: %+v", messages)
	}

	var persisted int
	if err := database.QueryRow(context.Background(), `
		SELECT COUNT(*) FROM project_chat_messages WHERE project_id = $1`, projectID).Scan(&persisted); err != nil {
		t.Fatalf("failed to count persisted messages: %v", err)
	}
	if persisted != 2 {
		t.Fatalf("expected two messages persisted for project, got %d", persisted)
	}
}

func TestProjectChatValidatesMessageLengthAndPagination(t *testing.T) {
	setupTestDatabase(t)
	var projectID int64
	if err := database.QueryRow(context.Background(), `SELECT id FROM projects WHERE owner_id = $1`, testUserID).Scan(&projectID); err != nil {
		t.Fatalf("failed to load test project: %v", err)
	}
	path := fmt.Sprintf("/api/projects/%d/chat", projectID)

	for _, body := range []string{"", "   ", strings.Repeat("x", maxChatMessageLength+1)} {
		response := httptest.NewRecorder()
		apiHandler(response, authenticatedTestRequest(http.MethodPost, path, fmt.Sprintf(`{"body":%q}`, body)))
		if response.Code != http.StatusBadRequest {
			t.Fatalf("expected invalid message to return %d, got %d: %s", http.StatusBadRequest, response.Code, response.Body)
		}
	}
	response := httptest.NewRecorder()
	apiHandler(response, authenticatedTestRequest(http.MethodPost, path, fmt.Sprintf(`{"body":%q}`, strings.Repeat("🙂", maxChatMessageLength))))
	if response.Code != http.StatusCreated {
		t.Fatalf("expected exactly max-length message to succeed, got %d: %s", response.Code, response.Body)
	}

	response = httptest.NewRecorder()
	apiHandler(response, authenticatedTestRequest(http.MethodGet, path+"?page_size=101", ""))
	if response.Code != http.StatusBadRequest {
		t.Fatalf("expected invalid page size to return %d, got %d", http.StatusBadRequest, response.Code)
	}
}
