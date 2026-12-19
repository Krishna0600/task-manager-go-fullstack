package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

var testUserID int64
var testSchemaSequence uint64

func setupTestDatabase(t *testing.T) {
	t.Helper()
	databaseURL := os.Getenv("DATABASE_URL")
	adminDatabase, err := connectDatabase()
	if err != nil {
		t.Skipf("PostgreSQL is not available: %v", err)
	}
	schema := fmt.Sprintf("taskmanager_test_%d_%d", os.Getpid(), atomic.AddUint64(&testSchemaSequence, 1))
	if _, err := adminDatabase.Exec(context.Background(), "CREATE SCHEMA "+schema); err != nil {
		adminDatabase.Close()
		t.Fatalf("failed to create isolated test schema: %v", err)
	}
	testConfig, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		_, _ = adminDatabase.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		adminDatabase.Close()
		t.Fatalf("failed to parse test database URL: %v", err)
	}
	if testConfig.ConnConfig.RuntimeParams == nil {
		testConfig.ConnConfig.RuntimeParams = make(map[string]string)
	}
	testConfig.ConnConfig.RuntimeParams["search_path"] = schema
	testDatabase, err := pgxpool.NewWithConfig(context.Background(), testConfig)
	if err != nil {
		_, _ = adminDatabase.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		adminDatabase.Close()
		t.Fatalf("failed to connect to isolated test schema: %v", err)
	}
	if err := testDatabase.Ping(context.Background()); err != nil {
		testDatabase.Close()
		_, _ = adminDatabase.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		adminDatabase.Close()
		t.Fatalf("failed to ping isolated test database: %v", err)
	}
	database = testDatabase
	t.Cleanup(func() {
		testDatabase.Close()
		if _, err := adminDatabase.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Errorf("failed to remove isolated test schema: %v", err)
		}
		adminDatabase.Close()
	})
	if err := migrateDatabase(context.Background()); err != nil {
		t.Fatalf("failed to apply database migrations: %v", err)
	}
	if err := database.QueryRow(context.Background(), `INSERT INTO users (email, password_hash, display_name) VALUES ('test@example.com', 'test-hash', 'Test User') RETURNING id`).Scan(&testUserID); err != nil {
		t.Fatalf("failed to create test user: %v", err)
	}
	var projectID int64
	if err := database.QueryRow(context.Background(), `INSERT INTO projects (name, owner_id) VALUES ('My tasks', $1) RETURNING id`, testUserID).Scan(&projectID); err != nil {
		t.Fatalf("failed to create test project: %v", err)
	}
	if _, err := database.Exec(context.Background(), `INSERT INTO project_members (project_id, user_id, role) VALUES ($1, $2, 'owner')`, projectID, testUserID); err != nil {
		t.Fatalf("failed to join test project: %v", err)
	}
}

func authenticatedTestRequest(method, target, body string) *http.Request {
	return userTestRequest(method, target, body, authenticatedUser{ID: testUserID})
}

func userTestRequest(method, target, body string, user authenticatedUser) *http.Request {
	request := httptest.NewRequest(method, target, strings.NewReader(body))
	return request.WithContext(context.WithValue(request.Context(), authUserContextKey, user))
}

func TestHealthHandler(t *testing.T) {
	responseRecorder := httptest.NewRecorder()
	healthHandler(responseRecorder, httptest.NewRequest(http.MethodGet, "/health", nil))
	if responseRecorder.Code != http.StatusOK {
		t.Fatalf("expected status %d, got %d", http.StatusOK, responseRecorder.Code)
	}
	var body HealthResponse
	if err := json.NewDecoder(responseRecorder.Body).Decode(&body); err != nil {
		t.Fatalf("failed to decode response body: %v", err)
	}
	if body.Status != "ok" {
		t.Fatalf("expected status %q, got %q", "ok", body.Status)
	}
}

func TestDatabaseMigrationsAreIdempotent(t *testing.T) {
	setupTestDatabase(t)
	if err := migrateDatabase(context.Background()); err != nil {
		t.Fatalf("second migration run failed: %v", err)
	}
	var migrationCount int
	if err := database.QueryRow(context.Background(), `SELECT COUNT(*) FROM schema_migrations`).Scan(&migrationCount); err != nil {
		t.Fatalf("failed to count migrations: %v", err)
	}
	if migrationCount != 7 {
		t.Fatalf("expected 7 recorded migrations, got %d", migrationCount)
	}
}

func TestHealthHandlerRejectsUnsupportedMethod(t *testing.T) {
	responseRecorder := httptest.NewRecorder()
	healthHandler(responseRecorder, httptest.NewRequest(http.MethodPost, "/health", nil))
	if responseRecorder.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected status %d, got %d", http.StatusMethodNotAllowed, responseRecorder.Code)
	}
}

func TestObservabilityMiddlewareAddsRequestIDAndRecovers(t *testing.T) {
	handler := observabilityMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("unexpected test panic")
	}))
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/test", nil))
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("expected recovered status %d, got %d", http.StatusInternalServerError, response.Code)
	}
	if response.Header().Get("X-Request-ID") == "" {
		t.Fatal("expected request ID response header")
	}
	if response.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("expected JSON error content type, got %q", response.Header().Get("Content-Type"))
	}
	var body map[string]string
	if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
		t.Fatalf("failed to decode error response: %v", err)
	}
	if body["error"] != "internal server error" {
		t.Fatalf("unexpected error response: %+v", body)
	}
}

func TestTaskRoutesRejectInvalidIDs(t *testing.T) {
	for _, path := range []string{"/tasks/", "/tasks/abc", "/tasks/0", "/tasks/-1", "/tasks/1/comments"} {
		t.Run(path, func(t *testing.T) {
			responseRecorder := httptest.NewRecorder()
			taskByIDHandler(responseRecorder, authenticatedTestRequest(http.MethodDelete, path, ""))
			if responseRecorder.Code != http.StatusBadRequest {
				t.Fatalf("expected status %d for %q, got %d", http.StatusBadRequest, path, responseRecorder.Code)
			}
		})
	}
}

func TestCreateTaskValidatesJSONAndTitle(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{name: "unknown field", body: `{"title":"Valid","extra":true}`},
		{name: "trailing JSON", body: `{"title":"Valid"} {}`},
		{name: "empty title", body: `{"title":"   "}`},
		{name: "title too long", body: `{"title":"` + strings.Repeat("a", maxTaskTitleLength+1) + `"}`},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			responseRecorder := httptest.NewRecorder()
			tasksHandler(responseRecorder, authenticatedTestRequest(http.MethodPost, "/tasks", test.body))
			if responseRecorder.Code != http.StatusBadRequest {
				t.Fatalf("expected status %d, got %d", http.StatusBadRequest, responseRecorder.Code)
			}
		})
	}
}

func TestTaskListRejectsInvalidSort(t *testing.T) {
	responseRecorder := httptest.NewRecorder()
	tasksHandler(responseRecorder, authenticatedTestRequest(http.MethodGet, "/tasks?sort=unexpected", ""))
	if responseRecorder.Code != http.StatusBadRequest {
		t.Fatalf("expected status %d, got %d", http.StatusBadRequest, responseRecorder.Code)
	}
}

func TestRegisterCreatesSecureSessionAndPersonalProject(t *testing.T) {
	setupTestDatabase(t)

	registerRequest := httptest.NewRequest(http.MethodPost, "/api/auth/register", strings.NewReader(
		`{"email":"New.User@Example.com","password":"correct horse battery","display_name":"New User"}`,
	))
	registerResponse := httptest.NewRecorder()
	authHandler(registerResponse, registerRequest)
	if registerResponse.Code != http.StatusOK {
		t.Fatalf("expected register status %d, got %d: %s", http.StatusOK, registerResponse.Code, registerResponse.Body)
	}

	var user authenticatedUser
	if err := json.NewDecoder(registerResponse.Body).Decode(&user); err != nil {
		t.Fatalf("failed to decode register response: %v", err)
	}
	if user.Email != "new.user@example.com" || user.CSRFToken == "" {
		t.Fatalf("unexpected registration response: %+v", user)
	}
	cookies := registerResponse.Result().Cookies()
	if len(cookies) == 0 || !cookies[0].HttpOnly || cookies[0].SameSite != http.SameSiteLaxMode {
		t.Fatalf("expected an HttpOnly SameSite session cookie, got %+v", cookies)
	}

	var projectCount int
	if err := database.QueryRow(context.Background(), `SELECT COUNT(*) FROM projects WHERE owner_id = $1`, user.ID).Scan(&projectCount); err != nil {
		t.Fatalf("failed to count personal projects: %v", err)
	}
	if projectCount != 1 {
		t.Fatalf("expected one personal project, got %d", projectCount)
	}

	duplicateResponse := httptest.NewRecorder()
	authHandler(duplicateResponse, httptest.NewRequest(http.MethodPost, "/api/auth/register", strings.NewReader(
		`{"email":"new.user@example.com","password":"correct horse battery"}`,
	)))
	if duplicateResponse.Code != http.StatusConflict {
		t.Fatalf("expected duplicate account status %d, got %d", http.StatusConflict, duplicateResponse.Code)
	}

	badLoginResponse := httptest.NewRecorder()
	authHandler(badLoginResponse, httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(
		`{"email":"new.user@example.com","password":"incorrect password"}`,
	)))
	if badLoginResponse.Code != http.StatusUnauthorized {
		t.Fatalf("expected invalid login status %d, got %d", http.StatusUnauthorized, badLoginResponse.Code)
	}

	loginResponse := httptest.NewRecorder()
	authHandler(loginResponse, httptest.NewRequest(http.MethodPost, "/api/auth/login", strings.NewReader(
		`{"email":"new.user@example.com","password":"correct horse battery"}`,
	)))
	if loginResponse.Code != http.StatusOK || len(loginResponse.Result().Cookies()) == 0 {
		t.Fatalf("expected successful login with session cookie, got %d", loginResponse.Code)
	}

	meRequest := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	meRequest.AddCookie(cookies[0])
	meResponse := httptest.NewRecorder()
	authHandler(meResponse, meRequest)
	if meResponse.Code != http.StatusOK {
		t.Fatalf("expected account status %d, got %d", http.StatusOK, meResponse.Code)
	}

	logoutRequest := httptest.NewRequest(http.MethodPost, "/api/auth/logout", strings.NewReader(`{}`))
	logoutRequest.AddCookie(cookies[0])
	logoutRequest.Header.Set("X-CSRF-Token", user.CSRFToken)
	logoutResponse := httptest.NewRecorder()
	authHandler(logoutResponse, logoutRequest)
	if logoutResponse.Code != http.StatusNoContent {
		t.Fatalf("expected logout status %d, got %d", http.StatusNoContent, logoutResponse.Code)
	}
	meAfterLogout := httptest.NewRequest(http.MethodGet, "/api/auth/me", nil)
	meAfterLogout.AddCookie(cookies[0])
	loggedOutResponse := httptest.NewRecorder()
	authHandler(loggedOutResponse, meAfterLogout)
	if loggedOutResponse.Code != http.StatusUnauthorized {
		t.Fatalf("expected revoked session status %d, got %d", http.StatusUnauthorized, loggedOutResponse.Code)
	}
}

func TestAuthenticationRequiresSessionAndCSRFForWrites(t *testing.T) {
	setupTestDatabase(t)

	unauthenticated := httptest.NewRecorder()
	requireAuthentication(http.HandlerFunc(tasksHandler)).ServeHTTP(unauthenticated, httptest.NewRequest(http.MethodGet, "/tasks", nil))
	if unauthenticated.Code != http.StatusUnauthorized {
		t.Fatalf("expected unauthenticated status %d, got %d", http.StatusUnauthorized, unauthenticated.Code)
	}

	cookie, user := createTestSession(t)
	request := httptest.NewRequest(http.MethodPost, "/tasks", strings.NewReader(`{"title":"Must include CSRF"}`))
	request.AddCookie(cookie)
	forbidden := httptest.NewRecorder()
	requireAuthentication(http.HandlerFunc(tasksHandler)).ServeHTTP(forbidden, request)
	if forbidden.Code != http.StatusForbidden {
		t.Fatalf("expected missing CSRF status %d, got %d", http.StatusForbidden, forbidden.Code)
	}

	request = httptest.NewRequest(http.MethodPost, "/tasks", strings.NewReader(`{"title":"Protected task"}`))
	request.AddCookie(cookie)
	request.Header.Set("X-CSRF-Token", user.CSRFToken)
	created := httptest.NewRecorder()
	requireAuthentication(http.HandlerFunc(tasksHandler)).ServeHTTP(created, request)
	if created.Code != http.StatusCreated {
		t.Fatalf("expected authenticated create status %d, got %d: %s", http.StatusCreated, created.Code, created.Body)
	}
}

func TestTaskDataIsIsolatedByUser(t *testing.T) {
	setupTestDatabase(t)

	createResponse := httptest.NewRecorder()
	tasksHandler(createResponse, authenticatedTestRequest(http.MethodPost, "/tasks", `{"title":"Private task"}`))
	if createResponse.Code != http.StatusCreated {
		t.Fatalf("expected create status %d, got %d", http.StatusCreated, createResponse.Code)
	}

	var otherUserID int64
	if err := database.QueryRow(context.Background(), `
		INSERT INTO users (email, password_hash, display_name)
		VALUES ('other@example.com', 'test-hash', 'Other User')
		RETURNING id`).Scan(&otherUserID); err != nil {
		t.Fatalf("failed to create second user: %v", err)
	}
	var otherProjectID int64
	if err := database.QueryRow(context.Background(), `INSERT INTO projects (name, owner_id) VALUES ('My tasks', $1) RETURNING id`, otherUserID).Scan(&otherProjectID); err != nil {
		t.Fatalf("failed to create second project: %v", err)
	}
	if _, err := database.Exec(context.Background(), `INSERT INTO project_members (project_id, user_id, role) VALUES ($1, $2, 'owner')`, otherProjectID, otherUserID); err != nil {
		t.Fatalf("failed to add second user to project: %v", err)
	}
	otherRequest := httptest.NewRequest(http.MethodGet, "/tasks", nil)
	otherRequest = otherRequest.WithContext(context.WithValue(otherRequest.Context(), authUserContextKey, authenticatedUser{ID: otherUserID}))
	otherResponse := httptest.NewRecorder()
	tasksHandler(otherResponse, otherRequest)
	var otherTasks TaskPage
	if err := json.NewDecoder(otherResponse.Body).Decode(&otherTasks); err != nil {
		t.Fatalf("failed to decode second user's tasks: %v", err)
	}
	if len(otherTasks.Items) != 0 {
		t.Fatalf("second user can see another user's tasks: %+v", otherTasks)
	}
}

func createTestSession(t *testing.T) (*http.Cookie, authenticatedUser) {
	t.Helper()
	token, err := randomToken()
	if err != nil {
		t.Fatalf("failed to generate test session: %v", err)
	}
	csrfToken, err := randomToken()
	if err != nil {
		t.Fatalf("failed to generate test CSRF token: %v", err)
	}
	if _, err := database.Exec(context.Background(), `
		INSERT INTO user_sessions (user_id, token_hash, csrf_token, expires_at)
		VALUES ($1, $2, $3, NOW() + INTERVAL '1 hour')`,
		testUserID, hashToken(token), csrfToken,
	); err != nil {
		t.Fatalf("failed to create test session: %v", err)
	}
	return &http.Cookie{Name: sessionCookieName, Value: token}, authenticatedUser{ID: testUserID, CSRFToken: csrfToken}
}

func TestTaskCRUDUsesDatabase(t *testing.T) {
	setupTestDatabase(t)

	createRequest := authenticatedTestRequest(http.MethodPost, "/tasks", `{"title":"Learn Go"}`)
	createResponse := httptest.NewRecorder()
	tasksHandler(createResponse, createRequest)
	if createResponse.Code != http.StatusCreated {
		t.Fatalf("expected create status %d, got %d", http.StatusCreated, createResponse.Code)
	}
	var created Task
	if err := json.NewDecoder(createResponse.Body).Decode(&created); err != nil {
		t.Fatalf("failed to decode create response: %v", err)
	}
	if created.ID != 1 || created.Title != "Learn Go" || created.Completed {
		t.Fatalf("unexpected created task: %+v", created)
	}

	updateRequest := authenticatedTestRequest(http.MethodPut, "/tasks/1", `{"completed":true}`)
	updateResponse := httptest.NewRecorder()
	taskByIDHandler(updateResponse, updateRequest)
	if updateResponse.Code != http.StatusOK {
		t.Fatalf("expected update status %d, got %d", http.StatusOK, updateResponse.Code)
	}
	var updated Task
	if err := json.NewDecoder(updateResponse.Body).Decode(&updated); err != nil {
		t.Fatalf("failed to decode update response: %v", err)
	}
	if !updated.Completed {
		t.Fatal("expected task to be completed")
	}

	listResponse := httptest.NewRecorder()
	tasksHandler(listResponse, authenticatedTestRequest(http.MethodGet, "/tasks", ""))
	var listed TaskPage
	if err := json.NewDecoder(listResponse.Body).Decode(&listed); err != nil {
		t.Fatalf("failed to decode list response: %v", err)
	}
	if len(listed.Items) != 1 || !listed.Items[0].Completed {
		t.Fatalf("unexpected list response: %+v", listed)
	}

	deleteResponse := httptest.NewRecorder()
	taskByIDHandler(deleteResponse, authenticatedTestRequest(http.MethodDelete, "/tasks/1", ""))
	if deleteResponse.Code != http.StatusNoContent {
		t.Fatalf("expected delete status %d, got %d", http.StatusNoContent, deleteResponse.Code)
	}
}

func TestCreateTaskRequiresTitle(t *testing.T) {
	setupTestDatabase(t)
	response := httptest.NewRecorder()
	tasksHandler(response, authenticatedTestRequest(http.MethodPost, "/tasks", `{"title":"   "}`))
	if response.Code != http.StatusBadRequest {
		t.Fatalf("expected status %d, got %d", http.StatusBadRequest, response.Code)
	}
}

func TestTaskNotFound(t *testing.T) {
	setupTestDatabase(t)
	response := httptest.NewRecorder()
	taskByIDHandler(response, authenticatedTestRequest(http.MethodDelete, "/tasks/999", ""))
	if response.Code != http.StatusNotFound {
		t.Fatalf("expected status %d, got %d", http.StatusNotFound, response.Code)
	}
}

func TestUpdateTaskTitle(t *testing.T) {
	setupTestDatabase(t)

	createResponse := httptest.NewRecorder()
	tasksHandler(createResponse, authenticatedTestRequest(http.MethodPost, "/tasks", `{"title":"Old title"}`))
	if createResponse.Code != http.StatusCreated {
		t.Fatalf("expected create status %d, got %d", http.StatusCreated, createResponse.Code)
	}

	updateResponse := httptest.NewRecorder()
	taskByIDHandler(updateResponse, authenticatedTestRequest(http.MethodPut, "/tasks/1", `{"title":"New title"}`))
	if updateResponse.Code != http.StatusOK {
		t.Fatalf("expected update status %d, got %d", http.StatusOK, updateResponse.Code)
	}

	var updated Task
	if err := json.NewDecoder(updateResponse.Body).Decode(&updated); err != nil {
		t.Fatalf("failed to decode update response: %v", err)
	}
	if updated.Title != "New title" {
		t.Fatalf("expected updated title %q, got %q", "New title", updated.Title)
	}
	if updated.Completed {
		t.Fatal("title update should preserve the completion state")
	}
}

func TestUpdateTaskRequiresTitleOrCompleted(t *testing.T) {
	setupTestDatabase(t)

	emptyTitleResponse := httptest.NewRecorder()
	taskByIDHandler(emptyTitleResponse, authenticatedTestRequest(http.MethodPut, "/tasks/1", `{"title":"   "}`))
	if emptyTitleResponse.Code != http.StatusBadRequest {
		t.Fatalf("expected empty title status %d, got %d", http.StatusBadRequest, emptyTitleResponse.Code)
	}

	emptyBodyResponse := httptest.NewRecorder()
	taskByIDHandler(emptyBodyResponse, authenticatedTestRequest(http.MethodPut, "/tasks/1", `{}`))
	if emptyBodyResponse.Code != http.StatusBadRequest {
		t.Fatalf("expected empty update status %d, got %d", http.StatusBadRequest, emptyBodyResponse.Code)
	}
}

func TestSearchAndSortTasks(t *testing.T) {
	setupTestDatabase(t)

	for _, title := range []string{"Learn Go", "Buy groceries", "Learn PostgreSQL"} {
		response := httptest.NewRecorder()
		tasksHandler(response, authenticatedTestRequest(http.MethodPost, "/tasks", `{"title":"`+title+`"}`))
		if response.Code != http.StatusCreated {
			t.Fatalf("expected create status %d, got %d", http.StatusCreated, response.Code)
		}
	}

	searchResponse := httptest.NewRecorder()
	tasksHandler(searchResponse, authenticatedTestRequest(http.MethodGet, "/tasks?search=learn&sort=title", ""))
	if searchResponse.Code != http.StatusOK {
		t.Fatalf("expected search status %d, got %d", http.StatusOK, searchResponse.Code)
	}

	var searched TaskPage
	if err := json.NewDecoder(searchResponse.Body).Decode(&searched); err != nil {
		t.Fatalf("failed to decode search response: %v", err)
	}
	if len(searched.Items) != 2 {
		t.Fatalf("expected 2 matching tasks, got %+v", searched)
	}
	if searched.Items[0].Title != "Learn Go" || searched.Items[1].Title != "Learn PostgreSQL" {
		t.Fatalf("unexpected title sort: %+v", searched)
	}

	newestResponse := httptest.NewRecorder()
	tasksHandler(newestResponse, authenticatedTestRequest(http.MethodGet, "/tasks?sort=newest", ""))
	var newest TaskPage
	if err := json.NewDecoder(newestResponse.Body).Decode(&newest); err != nil {
		t.Fatalf("failed to decode newest response: %v", err)
	}
	if len(newest.Items) != 3 || newest.Items[0].Title != "Learn PostgreSQL" {
		t.Fatalf("unexpected newest sort: %+v", newest)
	}
}

func TestTaskMetadataAndPagination(t *testing.T) {
	setupTestDatabase(t)

	createRequest := authenticatedTestRequest(http.MethodPost, "/tasks", `{
		"title":"Prepare release",
		"description":"Write release notes",
		"status":"in_progress",
		"priority":"high",
		"due_at":"2027-01-15T10:00:00Z",
		"tags":["release","go"]
	}`)
	createResponse := httptest.NewRecorder()
	tasksHandler(createResponse, createRequest)
	if createResponse.Code != http.StatusCreated {
		t.Fatalf("expected create status %d, got %d: %s", http.StatusCreated, createResponse.Code, createResponse.Body)
	}
	var created Task
	if err := json.NewDecoder(createResponse.Body).Decode(&created); err != nil {
		t.Fatalf("failed to decode task: %v", err)
	}
	if created.Status != "in_progress" || created.Priority != "high" || created.Description != "Write release notes" || len(created.Tags) != 2 || created.Completed {
		t.Fatalf("unexpected task metadata: %+v", created)
	}

	for _, title := range []string{"Review pull request", "Update docs"} {
		response := httptest.NewRecorder()
		tasksHandler(response, authenticatedTestRequest(http.MethodPost, "/tasks", `{"title":"`+title+`"}`))
		if response.Code != http.StatusCreated {
			t.Fatalf("expected create status %d, got %d", http.StatusCreated, response.Code)
		}
	}

	response := httptest.NewRecorder()
	tasksHandler(response, authenticatedTestRequest(http.MethodGet, "/tasks?status=in_progress&page=1&page_size=1", ""))
	var page TaskPage
	if err := json.NewDecoder(response.Body).Decode(&page); err != nil {
		t.Fatalf("failed to decode task page: %v", err)
	}
	if page.Total != 1 || page.Page != 1 || page.PageSize != 1 || len(page.Items) != 1 || page.Items[0].ID != created.ID {
		t.Fatalf("unexpected paginated result: %+v", page)
	}

	updateResponse := httptest.NewRecorder()
	taskByIDHandler(updateResponse, authenticatedTestRequest(http.MethodPut, fmt.Sprintf("/tasks/%d", created.ID), `{"status":"done","due_at":"","tags":["shipped"]}`))
	if updateResponse.Code != http.StatusOK {
		t.Fatalf("expected metadata update status %d, got %d: %s", http.StatusOK, updateResponse.Code, updateResponse.Body)
	}
	var updated Task
	if err := json.NewDecoder(updateResponse.Body).Decode(&updated); err != nil {
		t.Fatalf("failed to decode updated task: %v", err)
	}
	if updated.Status != "done" || !updated.Completed || updated.DueAt != nil || len(updated.Tags) != 1 || updated.Tags[0] != "shipped" {
		t.Fatalf("unexpected updated task: %+v", updated)
	}
}

func TestProjectInvitationsAndViewerPermissions(t *testing.T) {
	setupTestDatabase(t)

	createProjectResponse := httptest.NewRecorder()
	apiHandler(createProjectResponse, userTestRequest(http.MethodPost, "/api/projects", `{"name":"Launch"}`, authenticatedUser{ID: testUserID}))
	if createProjectResponse.Code != http.StatusCreated {
		t.Fatalf("expected project create status %d, got %d: %s", http.StatusCreated, createProjectResponse.Code, createProjectResponse.Body)
	}

	var project Project
	if err := json.NewDecoder(createProjectResponse.Body).Decode(&project); err != nil {
		t.Fatalf("failed to decode project: %v", err)
	}

	invitePath := fmt.Sprintf("/api/projects/%d/invitations", project.ID)
	inviteResponse := httptest.NewRecorder()
	apiHandler(inviteResponse, userTestRequest(http.MethodPost, invitePath, `{"email":"viewer@example.com","role":"viewer"}`, authenticatedUser{ID: testUserID}))
	if inviteResponse.Code != http.StatusCreated {
		t.Fatalf("expected invitation status %d, got %d: %s", http.StatusCreated, inviteResponse.Code, inviteResponse.Body)
	}
	var invitation ProjectInvitation
	if err := json.NewDecoder(inviteResponse.Body).Decode(&invitation); err != nil {
		t.Fatalf("failed to decode invitation: %v", err)
	}
	if invitation.Token == "" || invitation.Email != "viewer@example.com" {
		t.Fatalf("unexpected invitation: %+v", invitation)
	}

	var viewerID int64
	if err := database.QueryRow(context.Background(), `
		INSERT INTO users (email, password_hash, display_name)
		VALUES ('viewer@example.com', 'test-hash', 'Viewer')
		RETURNING id`).Scan(&viewerID); err != nil {
		t.Fatalf("failed to create invited user: %v", err)
	}
	acceptPath := "/api/invitations/" + invitation.Token + "/accept"
	acceptResponse := httptest.NewRecorder()
	apiHandler(acceptResponse, userTestRequest(http.MethodPost, acceptPath, `{}`, authenticatedUser{ID: viewerID, Email: "viewer@example.com"}))
	if acceptResponse.Code != http.StatusOK {
		t.Fatalf("expected invitation acceptance status %d, got %d: %s", http.StatusOK, acceptResponse.Code, acceptResponse.Body)
	}

	listResponse := httptest.NewRecorder()
	apiHandler(listResponse, userTestRequest(http.MethodGet, "/api/projects", "", authenticatedUser{ID: viewerID}))
	var projects []Project
	if err := json.NewDecoder(listResponse.Body).Decode(&projects); err != nil {
		t.Fatalf("failed to decode viewer projects: %v", err)
	}
	if len(projects) != 1 || projects[0].ID != project.ID || projects[0].Role != "viewer" {
		t.Fatalf("unexpected viewer projects: %+v", projects)
	}

	taskPath := fmt.Sprintf("/api/projects/%d/tasks", project.ID)
	writeResponse := httptest.NewRecorder()
	apiHandler(writeResponse, userTestRequest(http.MethodPost, taskPath, `{"title":"Viewer cannot write"}`, authenticatedUser{ID: viewerID, Email: "viewer@example.com"}))
	if writeResponse.Code != http.StatusForbidden {
		t.Fatalf("expected viewer write status %d, got %d", http.StatusForbidden, writeResponse.Code)
	}

	ownerWrite := httptest.NewRecorder()
	apiHandler(ownerWrite, userTestRequest(http.MethodPost, taskPath, `{"title":"Shared task"}`, authenticatedUser{ID: testUserID}))
	if ownerWrite.Code != http.StatusCreated {
		t.Fatalf("expected owner create status %d, got %d: %s", http.StatusCreated, ownerWrite.Code, ownerWrite.Body)
	}
	viewerRead := httptest.NewRecorder()
	apiHandler(viewerRead, userTestRequest(http.MethodGet, taskPath, "", authenticatedUser{ID: viewerID, Email: "viewer@example.com"}))
	var page TaskPage
	if err := json.NewDecoder(viewerRead.Body).Decode(&page); err != nil {
		t.Fatalf("failed to decode shared task page: %v", err)
	}
	if len(page.Items) != 1 || page.Items[0].Title != "Shared task" {
		t.Fatalf("viewer should see the shared task: %+v", page)
	}
}

func TestProjectImportExportRoundTrip(t *testing.T) {
	setupTestDatabase(t)
	var projectID int64
	if err := database.QueryRow(context.Background(), `SELECT id FROM projects WHERE owner_id = $1`, testUserID).Scan(&projectID); err != nil {
		t.Fatalf("failed to load test project: %v", err)
	}

	importPath := fmt.Sprintf("/api/projects/%d/import", projectID)
	importRequest := userTestRequest(http.MethodPost, importPath, `{"tasks":[
		{"title":"Imported task","description":"From backup","priority":"urgent","tags":["ops","backup"]},
		{"title":"Second task","status":"in_progress"}
	]}`, authenticatedUser{ID: testUserID})
	importResponse := httptest.NewRecorder()
	apiHandler(importResponse, importRequest)
	if importResponse.Code != http.StatusCreated {
		t.Fatalf("expected import status %d, got %d: %s", http.StatusCreated, importResponse.Code, importResponse.Body)
	}

	exportPath := fmt.Sprintf("/api/projects/%d/export", projectID)
	exportResponse := httptest.NewRecorder()
	apiHandler(exportResponse, userTestRequest(http.MethodGet, exportPath, "", authenticatedUser{ID: testUserID}))
	if exportResponse.Code != http.StatusOK {
		t.Fatalf("expected export status %d, got %d: %s", http.StatusOK, exportResponse.Code, exportResponse.Body)
	}
	var exported struct {
		Version int                 `json:"version"`
		Tasks   []CreateTaskRequest `json:"tasks"`
	}
	if err := json.NewDecoder(exportResponse.Body).Decode(&exported); err != nil {
		t.Fatalf("failed to decode export: %v", err)
	}
	if exported.Version != 1 || len(exported.Tasks) != 2 || exported.Tasks[0].Title != "Imported task" || exported.Tasks[0].Priority != "urgent" {
		t.Fatalf("unexpected project export: %+v", exported)
	}
}

func TestProjectEventHubRetainsLatestChange(t *testing.T) {
	hub := eventHub{subscribers: make(map[int64]map[chan projectEvent]struct{})}
	channel, unsubscribe := hub.subscribe(25)
	defer unsubscribe()
	hub.publish(projectEvent{ProjectID: 25, Action: "created"})
	hub.publish(projectEvent{ProjectID: 25, Action: "updated"})
	select {
	case event := <-channel:
		if event.Action != "updated" {
			t.Fatalf("expected latest update event, got %+v", event)
		}
	default:
		t.Fatal("expected project event")
	}
}

func TestProjectTaskReordering(t *testing.T) {
	setupTestDatabase(t)
	var projectID int64
	if err := database.QueryRow(context.Background(), `SELECT id FROM projects WHERE owner_id = $1`, testUserID).Scan(&projectID); err != nil {
		t.Fatalf("failed to load test project: %v", err)
	}

	taskPath := fmt.Sprintf("/api/projects/%d/tasks", projectID)
	taskIDs := make([]int, 0, 3)
	for _, title := range []string{"First", "Second", "Third"} {
		response := httptest.NewRecorder()
		apiHandler(response, userTestRequest(http.MethodPost, taskPath, `{"title":"`+title+`"}`, authenticatedUser{ID: testUserID}))
		if response.Code != http.StatusCreated {
			t.Fatalf("expected task create status %d, got %d: %s", http.StatusCreated, response.Code, response.Body)
		}
		var task Task
		if err := json.NewDecoder(response.Body).Decode(&task); err != nil {
			t.Fatalf("failed to decode task: %v", err)
		}
		taskIDs = append(taskIDs, task.ID)
	}

	orderRequest := fmt.Sprintf(`{"task_ids":[%d,%d,%d]}`, taskIDs[2], taskIDs[0], taskIDs[1])
	orderResponse := httptest.NewRecorder()
	apiHandler(orderResponse, userTestRequest(http.MethodPost, taskPath+"/order", orderRequest, authenticatedUser{ID: testUserID}))
	if orderResponse.Code != http.StatusOK {
		t.Fatalf("expected reorder status %d, got %d: %s", http.StatusOK, orderResponse.Code, orderResponse.Body)
	}

	listResponse := httptest.NewRecorder()
	apiHandler(listResponse, userTestRequest(http.MethodGet, taskPath+"?sort=manual", "", authenticatedUser{ID: testUserID}))
	var page TaskPage
	if err := json.NewDecoder(listResponse.Body).Decode(&page); err != nil {
		t.Fatalf("failed to decode ordered task page: %v", err)
	}
	if len(page.Items) != 3 || page.Items[0].ID != taskIDs[2] || page.Items[1].ID != taskIDs[0] || page.Items[2].ID != taskIDs[1] {
		t.Fatalf("unexpected task order: %+v", page.Items)
	}
}

func TestDeletedTaskCanBeRestored(t *testing.T) {
	setupTestDatabase(t)
	var projectID int64
	if err := database.QueryRow(context.Background(), `SELECT id FROM projects WHERE owner_id = $1`, testUserID).Scan(&projectID); err != nil {
		t.Fatalf("failed to load test project: %v", err)
	}

	taskPath := fmt.Sprintf("/api/projects/%d/tasks", projectID)
	createResponse := httptest.NewRecorder()
	apiHandler(createResponse, userTestRequest(http.MethodPost, taskPath, `{"title":"Undo me"}`, authenticatedUser{ID: testUserID}))
	var task Task
	if err := json.NewDecoder(createResponse.Body).Decode(&task); err != nil {
		t.Fatalf("failed to decode task: %v", err)
	}

	deleteResponse := httptest.NewRecorder()
	apiHandler(deleteResponse, userTestRequest(http.MethodDelete, taskPath+fmt.Sprintf("/%d", task.ID), "", authenticatedUser{ID: testUserID}))
	if deleteResponse.Code != http.StatusNoContent {
		t.Fatalf("expected delete status %d, got %d", http.StatusNoContent, deleteResponse.Code)
	}
	restoreResponse := httptest.NewRecorder()
	apiHandler(restoreResponse, userTestRequest(http.MethodPost, taskPath+fmt.Sprintf("/%d/restore", task.ID), `{}`, authenticatedUser{ID: testUserID}))
	if restoreResponse.Code != http.StatusOK {
		t.Fatalf("expected restore status %d, got %d: %s", http.StatusOK, restoreResponse.Code, restoreResponse.Body)
	}
	var restored Task
	if err := json.NewDecoder(restoreResponse.Body).Decode(&restored); err != nil {
		t.Fatalf("failed to decode restored task: %v", err)
	}
	if restored.ID != task.ID || restored.Title != "Undo me" {
		t.Fatalf("unexpected restored task: %+v", restored)
	}
}

func TestTaskAssignmentRequiresProjectMembershipAndCanBeCleared(t *testing.T) {
	setupTestDatabase(t)
	var projectID int64
	if err := database.QueryRow(context.Background(), `SELECT id FROM projects WHERE owner_id = $1`, testUserID).Scan(&projectID); err != nil {
		t.Fatalf("failed to load test project: %v", err)
	}
	var outsiderID int64
	if err := database.QueryRow(context.Background(), `
		INSERT INTO users (email, password_hash, display_name)
		VALUES ('outsider@example.com', 'test-hash', 'Outsider') RETURNING id`).Scan(&outsiderID); err != nil {
		t.Fatalf("failed to create outsider: %v", err)
	}
	taskPath := fmt.Sprintf("/api/projects/%d/tasks", projectID)
	response := httptest.NewRecorder()
	apiHandler(response, userTestRequest(http.MethodPost, taskPath,
		fmt.Sprintf(`{"title":"Rejected assignment","assigned_to":%d}`, outsiderID),
		authenticatedUser{ID: testUserID}))
	if response.Code != http.StatusBadRequest {
		t.Fatalf("expected non-member assignment rejection, got %d: %s", response.Code, response.Body)
	}

	var memberID int64
	if err := database.QueryRow(context.Background(), `
		INSERT INTO users (email, password_hash, display_name)
		VALUES ('member@example.com', 'test-hash', 'Project Member') RETURNING id`).Scan(&memberID); err != nil {
		t.Fatalf("failed to create project member: %v", err)
	}
	if _, err := database.Exec(context.Background(), `
		INSERT INTO project_members (project_id, user_id, role) VALUES ($1, $2, 'editor')`, projectID, memberID); err != nil {
		t.Fatalf("failed to add project member: %v", err)
	}
	createResponse := httptest.NewRecorder()
	apiHandler(createResponse, userTestRequest(http.MethodPost, taskPath,
		fmt.Sprintf(`{"title":"Assignable task","assigned_to":%d}`, memberID), authenticatedUser{ID: testUserID}))
	if createResponse.Code != http.StatusCreated {
		t.Fatalf("expected task creation status %d, got %d: %s", http.StatusCreated, createResponse.Code, createResponse.Body)
	}
	var task Task
	if err := json.NewDecoder(createResponse.Body).Decode(&task); err != nil {
		t.Fatalf("failed to decode task: %v", err)
	}
	if task.AssignedTo == nil || *task.AssignedTo != memberID || task.AssigneeName != "Project Member" {
		t.Fatalf("unexpected task creation assignment: %+v", task)
	}
	var unread int
	if err := database.QueryRow(context.Background(), `
		SELECT COUNT(*) FROM notifications WHERE recipient_id = $1 AND kind = 'task_assigned'`, memberID).Scan(&unread); err != nil {
		t.Fatalf("failed to count assignment notifications: %v", err)
	}
	if unread != 1 {
		t.Fatalf("expected one assignment notification, got %d", unread)
	}
	selfAssignment := httptest.NewRecorder()
	apiHandler(selfAssignment, userTestRequest(http.MethodPost, taskPath,
		fmt.Sprintf(`{"title":"Self assignment","assigned_to":%d}`, testUserID), authenticatedUser{ID: testUserID}))
	if selfAssignment.Code != http.StatusCreated {
		t.Fatalf("expected self-assignment status %d, got %d: %s", http.StatusCreated, selfAssignment.Code, selfAssignment.Body)
	}
	if err := database.QueryRow(context.Background(), `
		SELECT COUNT(*) FROM notifications WHERE recipient_id = $1 AND kind = 'task_assigned'`, testUserID).Scan(&unread); err != nil {
		t.Fatalf("failed to count self-assignment notifications: %v", err)
	}
	if unread != 0 {
		t.Fatalf("actor should not receive their own assignment notification, got %d", unread)
	}
	rejectUpdate := httptest.NewRecorder()
	apiHandler(rejectUpdate, userTestRequest(http.MethodPut,
		fmt.Sprintf("%s/%d", taskPath, task.ID),
		fmt.Sprintf(`{"assigned_to":%d}`, outsiderID), authenticatedUser{ID: testUserID}))
	if rejectUpdate.Code != http.StatusBadRequest {
		t.Fatalf("expected non-member update assignment rejection, got %d: %s", rejectUpdate.Code, rejectUpdate.Body)
	}
	updateResponse := httptest.NewRecorder()
	apiHandler(updateResponse, userTestRequest(http.MethodPut,
		fmt.Sprintf("%s/%d", taskPath, task.ID),
		`{"assigned_to":null}`, authenticatedUser{ID: testUserID}))
	if updateResponse.Code != http.StatusOK {
		t.Fatalf("expected unassign status %d, got %d: %s", http.StatusOK, updateResponse.Code, updateResponse.Body)
	}
	var updated Task
	if err := json.NewDecoder(updateResponse.Body).Decode(&updated); err != nil {
		t.Fatalf("failed to decode assigned task: %v", err)
	}
	if updated.AssignedTo != nil {
		t.Fatalf("expected task to be unassigned, got %+v", updated.AssignedTo)
	}
	reassignResponse := httptest.NewRecorder()
	apiHandler(reassignResponse, userTestRequest(http.MethodPut,
		fmt.Sprintf("%s/%d", taskPath, task.ID), fmt.Sprintf(`{"assigned_to":%d}`, memberID), authenticatedUser{ID: testUserID}))
	if reassignResponse.Code != http.StatusOK {
		t.Fatalf("expected reassign status %d, got %d: %s", http.StatusOK, reassignResponse.Code, reassignResponse.Body)
	}
	if err := database.QueryRow(context.Background(), `
		SELECT COUNT(*) FROM notifications WHERE recipient_id = $1 AND kind = 'task_assigned'`, memberID).Scan(&unread); err != nil {
		t.Fatalf("failed to count reassignment notifications: %v", err)
	}
	if unread != 2 {
		t.Fatalf("expected assignment notifications for create and reassign, got %d", unread)
	}
}

func TestProjectTaskCreatorAndAssigneePermissions(t *testing.T) {
	setupTestDatabase(t)
	var projectID int64
	if err := database.QueryRow(context.Background(), `SELECT id FROM projects WHERE owner_id = $1`, testUserID).Scan(&projectID); err != nil {
		t.Fatalf("failed to load test project: %v", err)
	}
	var assigneeID, otherMemberID int64
	for _, member := range []struct {
		email string
		name  string
		id    *int64
	}{
		{email: "task-assignee@example.com", name: "Task Assignee", id: &assigneeID},
		{email: "other-member@example.com", name: "Other Member", id: &otherMemberID},
	} {
		if err := database.QueryRow(context.Background(), `
			INSERT INTO users (email, password_hash, display_name)
			VALUES ($1, 'test-hash', $2) RETURNING id`, member.email, member.name).Scan(member.id); err != nil {
			t.Fatalf("failed to create project member: %v", err)
		}
		if _, err := database.Exec(context.Background(), `
			INSERT INTO project_members (project_id, user_id, role) VALUES ($1, $2, 'editor')`, projectID, *member.id); err != nil {
			t.Fatalf("failed to add project member: %v", err)
		}
	}

	taskPath := fmt.Sprintf("/api/projects/%d/tasks", projectID)
	createResponse := httptest.NewRecorder()
	apiHandler(createResponse, userTestRequest(http.MethodPost, taskPath,
		`{"title":"Initial task"}`, authenticatedUser{ID: testUserID}))
	if createResponse.Code != http.StatusCreated {
		t.Fatalf("expected task creation, got %d: %s", createResponse.Code, createResponse.Body)
	}
	var task Task
	if err := json.NewDecoder(createResponse.Body).Decode(&task); err != nil {
		t.Fatalf("failed to decode task: %v", err)
	}
	taskItemPath := fmt.Sprintf("%s/%d", taskPath, task.ID)

	creatorEdit := httptest.NewRecorder()
	apiHandler(creatorEdit, userTestRequest(http.MethodPut, taskItemPath,
		fmt.Sprintf(`{"title":"Creator edit","description":"Updated details","assigned_to":%d}`, assigneeID),
		authenticatedUser{ID: testUserID}))
	if creatorEdit.Code != http.StatusOK {
		t.Fatalf("expected creator edit and assignment to succeed, got %d: %s", creatorEdit.Code, creatorEdit.Body)
	}
	if err := json.NewDecoder(creatorEdit.Body).Decode(&task); err != nil {
		t.Fatalf("failed to decode creator edit: %v", err)
	}
	if task.Title != "Creator edit" || task.Description != "Updated details" || task.AssignedTo == nil || *task.AssignedTo != assigneeID {
		t.Fatalf("creator edit did not update task details and assignment: %+v", task)
	}

	assigneeStatus := httptest.NewRecorder()
	apiHandler(assigneeStatus, userTestRequest(http.MethodPut, taskItemPath,
		`{"status":"in_progress"}`, authenticatedUser{ID: assigneeID}))
	if assigneeStatus.Code != http.StatusOK {
		t.Fatalf("expected assigned member to change status, got %d: %s", assigneeStatus.Code, assigneeStatus.Body)
	}
	if err := json.NewDecoder(assigneeStatus.Body).Decode(&task); err != nil {
		t.Fatalf("failed to decode assignee status update: %v", err)
	}
	if task.Status != "in_progress" || task.Title != "Creator edit" || task.Description != "Updated details" ||
		task.AssignedTo == nil || *task.AssignedTo != assigneeID || task.WorkerID == nil || *task.WorkerID != assigneeID {
		t.Fatalf("assignee status update changed task details or lost attribution: %+v", task)
	}

	for _, body := range []string{
		`{"status":"done"}`,
		`{"title":"Unauthorized edit"}`,
		`{"assigned_to":null}`,
	} {
		response := httptest.NewRecorder()
		apiHandler(response, userTestRequest(http.MethodPut, taskItemPath, body, authenticatedUser{ID: otherMemberID}))
		if response.Code != http.StatusForbidden {
			t.Fatalf("expected non-assignee rejection for %s, got %d: %s", body, response.Code, response.Body)
		}
	}
	for _, body := range []string{`{"title":"Unauthorized edit"}`, `{"assigned_to":null}`} {
		response := httptest.NewRecorder()
		apiHandler(response, userTestRequest(http.MethodPut, taskItemPath, body, authenticatedUser{ID: assigneeID}))
		if response.Code != http.StatusForbidden {
			t.Fatalf("expected assignee detail/assignment rejection for %s, got %d: %s", body, response.Code, response.Body)
		}
	}

	unauthorizedDelete := httptest.NewRecorder()
	apiHandler(unauthorizedDelete, userTestRequest(http.MethodDelete, taskItemPath, "", authenticatedUser{ID: assigneeID}))
	if unauthorizedDelete.Code != http.StatusForbidden {
		t.Fatalf("expected assignee delete rejection, got %d: %s", unauthorizedDelete.Code, unauthorizedDelete.Body)
	}
	creatorDelete := httptest.NewRecorder()
	apiHandler(creatorDelete, userTestRequest(http.MethodDelete, taskItemPath, "", authenticatedUser{ID: testUserID}))
	if creatorDelete.Code != http.StatusNoContent {
		t.Fatalf("expected creator delete, got %d: %s", creatorDelete.Code, creatorDelete.Body)
	}
	unauthorizedRestore := httptest.NewRecorder()
	apiHandler(unauthorizedRestore, userTestRequest(http.MethodPost, taskItemPath+"/restore", `{}`, authenticatedUser{ID: assigneeID}))
	if unauthorizedRestore.Code != http.StatusForbidden {
		t.Fatalf("expected assignee restore rejection, got %d: %s", unauthorizedRestore.Code, unauthorizedRestore.Body)
	}
	creatorRestore := httptest.NewRecorder()
	apiHandler(creatorRestore, userTestRequest(http.MethodPost, taskItemPath+"/restore", `{}`, authenticatedUser{ID: testUserID}))
	if creatorRestore.Code != http.StatusOK {
		t.Fatalf("expected creator restore, got %d: %s", creatorRestore.Code, creatorRestore.Body)
	}
}

func TestTaskLifecycleAttributionLockingAndOwnerReopen(t *testing.T) {
	setupTestDatabase(t)
	var projectID int64
	if err := database.QueryRow(context.Background(), `SELECT id FROM projects WHERE owner_id = $1`, testUserID).Scan(&projectID); err != nil {
		t.Fatalf("failed to load test project: %v", err)
	}
	var editorID int64
	if err := database.QueryRow(context.Background(), `
		INSERT INTO users (email, password_hash, display_name)
		VALUES ('lifecycle-editor@example.com', 'test-hash', 'Lifecycle Editor') RETURNING id`).Scan(&editorID); err != nil {
		t.Fatalf("failed to create project editor: %v", err)
	}
	if _, err := database.Exec(context.Background(), `
		INSERT INTO project_members (project_id, user_id, role) VALUES ($1, $2, 'editor')`, projectID, editorID); err != nil {
		t.Fatalf("failed to add project editor: %v", err)
	}

	taskPath := fmt.Sprintf("/api/projects/%d/tasks", projectID)
	createResponse := httptest.NewRecorder()
	apiHandler(createResponse, userTestRequest(http.MethodPost, taskPath,
		fmt.Sprintf(`{"title":"Optional fields","assigned_to":%d}`, editorID), authenticatedUser{ID: testUserID}))
	if createResponse.Code != http.StatusCreated {
		t.Fatalf("expected task creation without priority/due date, got %d: %s", createResponse.Code, createResponse.Body)
	}
	var task Task
	if err := json.NewDecoder(createResponse.Body).Decode(&task); err != nil {
		t.Fatalf("failed to decode task: %v", err)
	}
	if task.Priority != "normal" || task.DueAt != nil || task.CreatedBy == nil || *task.CreatedBy != testUserID || task.CreatorName != "Test User" {
		t.Fatalf("unexpected optional-field defaults or creator attribution: %+v", task)
	}

	taskItemPath := fmt.Sprintf("%s/%d", taskPath, task.ID)
	progressResponse := httptest.NewRecorder()
	apiHandler(progressResponse, userTestRequest(http.MethodPut, taskItemPath,
		`{"status":"in_progress"}`, authenticatedUser{ID: editorID}))
	if progressResponse.Code != http.StatusOK {
		t.Fatalf("expected editor status change, got %d: %s", http.StatusOK, progressResponse.Body)
	}
	if err := json.NewDecoder(progressResponse.Body).Decode(&task); err != nil {
		t.Fatalf("failed to decode in-progress task: %v", err)
	}
	if task.WorkerID == nil || *task.WorkerID != editorID || task.WorkerName != "Lifecycle Editor" {
		t.Fatalf("expected moving editor to be attributed as worker: %+v", task)
	}

	completeResponse := httptest.NewRecorder()
	apiHandler(completeResponse, userTestRequest(http.MethodPut, taskItemPath,
		`{"status":"done"}`, authenticatedUser{ID: editorID}))
	if completeResponse.Code != http.StatusOK {
		t.Fatalf("expected task completion, got %d: %s", completeResponse.Code, completeResponse.Body)
	}
	if err := json.NewDecoder(completeResponse.Body).Decode(&task); err != nil {
		t.Fatalf("failed to decode completed task: %v", err)
	}
	if task.CompletedBy == nil || *task.CompletedBy != editorID || task.CompleterName != "Lifecycle Editor" || task.CompletedAt == nil || task.CompletedAt.IsZero() {
		t.Fatalf("expected completer and completion timestamp: %+v", task)
	}

	for _, body := range []string{`{"title":"Changed"}`, `{"status":"todo"}`, `{"priority":"urgent","assigned_to":null}`} {
		response := httptest.NewRecorder()
		apiHandler(response, userTestRequest(http.MethodPut, taskItemPath, body, authenticatedUser{ID: editorID}))
		if response.Code != http.StatusConflict {
			t.Fatalf("expected completed-task edit to be locked for %s, got %d: %s", body, response.Code, response.Body)
		}
	}

	commentResponse := httptest.NewRecorder()
	apiHandler(commentResponse, userTestRequest(http.MethodPost, taskItemPath+"/comments",
		`{"body":"Still discussable"}`, authenticatedUser{ID: editorID}))
	if commentResponse.Code != http.StatusCreated {
		t.Fatalf("expected comments to remain available on completed task, got %d: %s", commentResponse.Code, commentResponse.Body)
	}

	reopenPath := taskItemPath + "/reopen"
	nonOwnerResponse := httptest.NewRecorder()
	apiHandler(nonOwnerResponse, userTestRequest(http.MethodPost, reopenPath, `{}`, authenticatedUser{ID: editorID}))
	if nonOwnerResponse.Code != http.StatusForbidden {
		t.Fatalf("expected non-owner reopen to be forbidden, got %d: %s", nonOwnerResponse.Code, nonOwnerResponse.Body)
	}
	ownerResponse := httptest.NewRecorder()
	apiHandler(ownerResponse, userTestRequest(http.MethodPost, reopenPath, `{}`, authenticatedUser{ID: testUserID}))
	if ownerResponse.Code != http.StatusOK {
		t.Fatalf("expected owner reopen, got %d: %s", http.StatusOK, ownerResponse.Body)
	}
	var reopenedStatus string
	var completedBy *int64
	var completedAt *time.Time
	if err := database.QueryRow(context.Background(), `
		SELECT status, completed_by, completed_at FROM tasks WHERE id = $1`, task.ID).
		Scan(&reopenedStatus, &completedBy, &completedAt); err != nil {
		t.Fatalf("failed to verify reopened task: %v", err)
	}
	if reopenedStatus != "todo" || completedBy != nil || completedAt != nil {
		t.Fatalf("reopen did not clear current completion state: status=%q completer=%v completed_at=%v", reopenedStatus, completedBy, completedAt)
	}
	var reopenAuditCount int
	if err := database.QueryRow(context.Background(), `
		SELECT COUNT(*) FROM audit_events
		WHERE project_id = $1 AND entity_type = 'task' AND entity_id = $2 AND actor_id = $3 AND action = 'reopened'`,
		projectID, task.ID, testUserID).Scan(&reopenAuditCount); err != nil {
		t.Fatalf("failed to verify reopen audit history: %v", err)
	}
	if reopenAuditCount != 1 {
		t.Fatalf("expected one owner reopen audit event, got %d", reopenAuditCount)
	}
	editableResponse := httptest.NewRecorder()
	apiHandler(editableResponse, userTestRequest(http.MethodPut, taskItemPath,
		`{"title":"Editable again"}`, authenticatedUser{ID: testUserID}))
	if editableResponse.Code != http.StatusOK {
		t.Fatalf("expected reopened task to be editable, got %d: %s", editableResponse.Code, editableResponse.Body)
	}
}

func TestCommentsNotificationsArePrivateAndDoNotNotifyActor(t *testing.T) {
	setupTestDatabase(t)
	var projectID int64
	if err := database.QueryRow(context.Background(), `SELECT id FROM projects WHERE owner_id = $1`, testUserID).Scan(&projectID); err != nil {
		t.Fatalf("failed to load test project: %v", err)
	}
	var memberID, outsiderID int64
	if err := database.QueryRow(context.Background(), `
		INSERT INTO users (email, password_hash, display_name)
		VALUES ('commenter@example.com', 'test-hash', 'Commenter') RETURNING id`).Scan(&memberID); err != nil {
		t.Fatalf("failed to create commenter: %v", err)
	}
	if err := database.QueryRow(context.Background(), `
		INSERT INTO users (email, password_hash, display_name)
		VALUES ('outsider@example.com', 'test-hash', 'Outsider') RETURNING id`).Scan(&outsiderID); err != nil {
		t.Fatalf("failed to create outsider: %v", err)
	}
	if _, err := database.Exec(context.Background(), `
		INSERT INTO project_members (project_id, user_id, role) VALUES ($1, $2, 'editor')`, projectID, memberID); err != nil {
		t.Fatalf("failed to add commenter: %v", err)
	}
	taskPath := fmt.Sprintf("/api/projects/%d/tasks", projectID)
	createResponse := httptest.NewRecorder()
	apiHandler(createResponse, userTestRequest(http.MethodPost, taskPath, `{"title":"Commented task"}`, authenticatedUser{ID: testUserID}))
	var task Task
	if err := json.NewDecoder(createResponse.Body).Decode(&task); err != nil {
		t.Fatalf("failed to decode task: %v", err)
	}
	commentsPath := fmt.Sprintf("%s/%d/comments", taskPath, task.ID)
	createComment := httptest.NewRecorder()
	apiHandler(createComment, userTestRequest(http.MethodPost, commentsPath,
		`{"body":"Looks good"}`, authenticatedUser{ID: memberID}))
	if createComment.Code != http.StatusCreated {
		t.Fatalf("expected comment creation status %d, got %d: %s", http.StatusCreated, createComment.Code, createComment.Body)
	}
	var comment TaskComment
	if err := json.NewDecoder(createComment.Body).Decode(&comment); err != nil {
		t.Fatalf("failed to decode comment: %v", err)
	}
	if comment.AuthorID != memberID || comment.AuthorName != "Commenter" || comment.Body != "Looks good" || comment.CreatedAt.IsZero() {
		t.Fatalf("unexpected comment: %+v", comment)
	}
	listComments := httptest.NewRecorder()
	apiHandler(listComments, userTestRequest(http.MethodGet, commentsPath, "", authenticatedUser{ID: testUserID}))
	var comments []TaskComment
	if err := json.NewDecoder(listComments.Body).Decode(&comments); err != nil {
		t.Fatalf("failed to decode comments: %v", err)
	}
	if listComments.Code != http.StatusOK || len(comments) != 1 || comments[0].ID != comment.ID {
		t.Fatalf("unexpected comment list status/body: %d %+v", listComments.Code, comments)
	}

	ownerNotifications := httptest.NewRecorder()
	apiHandler(ownerNotifications, userTestRequest(http.MethodGet, "/api/notifications", "", authenticatedUser{ID: testUserID}))
	var ownerPage NotificationPage
	if err := json.NewDecoder(ownerNotifications.Body).Decode(&ownerPage); err != nil {
		t.Fatalf("failed to decode owner notifications: %v", err)
	}
	if ownerPage.UnreadCount != 1 || len(ownerPage.Items) != 1 || ownerPage.Items[0].Kind != "task_comment" {
		t.Fatalf("expected one comment notification for owner, got %+v", ownerPage)
	}
	actorNotifications := httptest.NewRecorder()
	apiHandler(actorNotifications, userTestRequest(http.MethodGet, "/api/notifications", "", authenticatedUser{ID: memberID}))
	var actorPage NotificationPage
	if err := json.NewDecoder(actorNotifications.Body).Decode(&actorPage); err != nil {
		t.Fatalf("failed to decode actor notifications: %v", err)
	}
	if actorPage.UnreadCount != 0 || len(actorPage.Items) != 0 {
		t.Fatalf("actor should not receive their own comment notification: %+v", actorPage)
	}
	outsiderNotifications := httptest.NewRecorder()
	apiHandler(outsiderNotifications, userTestRequest(http.MethodGet, "/api/notifications", "", authenticatedUser{ID: outsiderID}))
	var outsiderPage NotificationPage
	if err := json.NewDecoder(outsiderNotifications.Body).Decode(&outsiderPage); err != nil {
		t.Fatalf("failed to decode outsider notifications: %v", err)
	}
	if outsiderPage.UnreadCount != 0 || len(outsiderPage.Items) != 0 {
		t.Fatalf("outsider should not see project notifications: %+v", outsiderPage)
	}
	readOther := httptest.NewRecorder()
	apiHandler(readOther, userTestRequest(http.MethodPost,
		fmt.Sprintf("/api/notifications/%d/read", ownerPage.Items[0].ID), `{}`, authenticatedUser{ID: memberID}))
	if readOther.Code != http.StatusNotFound {
		t.Fatalf("expected notification isolation status %d, got %d", http.StatusNotFound, readOther.Code)
	}
	readOwn := httptest.NewRecorder()
	apiHandler(readOwn, userTestRequest(http.MethodPost,
		fmt.Sprintf("/api/notifications/%d/read", ownerPage.Items[0].ID), `{}`, authenticatedUser{ID: testUserID}))
	if readOwn.Code != http.StatusNoContent {
		t.Fatalf("expected own notification read status %d, got %d: %s", http.StatusNoContent, readOwn.Code, readOwn.Body)
	}
}
