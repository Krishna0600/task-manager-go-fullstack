package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net"
	"net/http"
	"net/mail"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/bcrypt"
)

const (
	sessionCookieName = "taskmanager_session"
	sessionDuration   = 14 * 24 * time.Hour
)

type contextKey string

const authUserContextKey contextKey = "authenticated-user"

type authenticatedUser struct {
	ID          int64  `json:"id"`
	Email       string `json:"email"`
	DisplayName string `json:"display_name"`
	CSRFToken   string `json:"csrf_token,omitempty"`
}

type authRequest struct {
	Email       string `json:"email"`
	Password    string `json:"password"`
	DisplayName string `json:"display_name,omitempty"`
}

type authAttempt struct {
	count   int
	expires time.Time
}

type authLimiter struct {
	mu       sync.Mutex
	attempts map[string]authAttempt
}

var loginLimiter = authLimiter{attempts: make(map[string]authAttempt)}
var registrationLimiter = authLimiter{attempts: make(map[string]authAttempt)}

func (limiter *authLimiter) allow(key string, limit int, window time.Duration) bool {
	now := time.Now()
	limiter.mu.Lock()
	defer limiter.mu.Unlock()
	if len(limiter.attempts) >= 4096 {
		for item, attempt := range limiter.attempts {
			if !attempt.expires.After(now) {
				delete(limiter.attempts, item)
			}
		}
	}
	attempt := limiter.attempts[key]
	if len(limiter.attempts) >= 8192 && !attempt.expires.After(now) {
		return false
	}
	if !attempt.expires.After(now) {
		attempt = authAttempt{expires: now.Add(window)}
	}
	if attempt.count >= limit {
		limiter.attempts[key] = attempt
		return false
	}
	attempt.count++
	limiter.attempts[key] = attempt
	return true
}

func (limiter *authLimiter) clear(key string) {
	limiter.mu.Lock()
	delete(limiter.attempts, key)
	limiter.mu.Unlock()
}

func userFromRequest(r *http.Request) (authenticatedUser, bool) {
	user, ok := r.Context().Value(authUserContextKey).(authenticatedUser)
	return user, ok
}

func requireAuthentication(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(sessionCookieName)
		if err != nil || cookie.Value == "" {
			writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		tokenHash := hashToken(cookie.Value)
		var user authenticatedUser
		err = database.QueryRow(r.Context(), `
			SELECT users.id, users.email, users.display_name, user_sessions.csrf_token
			FROM user_sessions
			JOIN users ON users.id = user_sessions.user_id
			WHERE user_sessions.token_hash = $1 AND user_sessions.expires_at > NOW()`,
			tokenHash,
		).Scan(&user.ID, &user.Email, &user.DisplayName, &user.CSRFToken)
		if errors.Is(err, pgx.ErrNoRows) {
			clearSessionCookie(w)
			writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to authenticate request")
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions &&
			r.Header.Get("X-CSRF-Token") != user.CSRFToken {
			writeError(w, http.StatusForbidden, "invalid CSRF token")
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), authUserContextKey, user)))
	})
}

func authHandler(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/api/auth/register" && r.Method == http.MethodPost:
		registerHandler(w, r)
	case r.URL.Path == "/api/auth/login" && r.Method == http.MethodPost:
		loginHandler(w, r)
	case r.URL.Path == "/api/auth/me" && r.Method == http.MethodGet:
		meHandler(w, r)
	case r.URL.Path == "/api/auth/logout" && r.Method == http.MethodPost:
		requireAuthentication(http.HandlerFunc(logoutHandler)).ServeHTTP(w, r)
	default:
		writeError(w, http.StatusNotFound, "not found")
	}
}

func registerHandler(w http.ResponseWriter, r *http.Request) {
	if !registrationLimiter.allow(remoteAddress(r)+":register", 5, 15*time.Minute) {
		writeError(w, http.StatusTooManyRequests, "too many registration attempts; try again later")
		return
	}
	var request authRequest
	if !decodeJSONBody(w, r, &request) {
		return
	}
	email, ok := normalizeEmail(request.Email)
	if !ok {
		writeError(w, http.StatusBadRequest, "valid email is required")
		return
	}
	if len([]rune(request.Password)) < 12 || len(request.Password) > 72 {
		writeError(w, http.StatusBadRequest, "password must contain at least 12 characters and be 72 bytes or fewer")
		return
	}
	displayName := strings.TrimSpace(request.DisplayName)
	if displayName == "" {
		displayName = email
	}
	if len([]rune(displayName)) > 80 {
		writeError(w, http.StatusBadRequest, "display name must be 80 characters or fewer")
		return
	}
	passwordHash, err := bcrypt.GenerateFromPassword([]byte(request.Password), bcrypt.DefaultCost)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create account")
		return
	}

	tx, err := database.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create account")
		return
	}
	defer tx.Rollback(r.Context())

	var user authenticatedUser
	err = tx.QueryRow(r.Context(), `
		INSERT INTO users (email, password_hash, display_name)
		VALUES ($1, $2, $3)
		RETURNING id, email, display_name`,
		email, string(passwordHash), displayName,
	).Scan(&user.ID, &user.Email, &user.DisplayName)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			writeError(w, http.StatusConflict, "an account with that email already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to create account")
		return
	}
	var projectID int64
	if err := tx.QueryRow(r.Context(), `INSERT INTO projects (name, owner_id) VALUES ('My tasks', $1) RETURNING id`, user.ID).Scan(&projectID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create account workspace")
		return
	}
	if _, err := tx.Exec(r.Context(), `INSERT INTO project_members (project_id, user_id, role) VALUES ($1, $2, 'owner')`, projectID, user.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create account workspace")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create account")
		return
	}
	issueSession(w, r, user)
}

func loginHandler(w http.ResponseWriter, r *http.Request) {
	var request authRequest
	if !decodeJSONBody(w, r, &request) {
		return
	}
	attemptKey := remoteAddress(r) + ":" + strings.ToLower(strings.TrimSpace(request.Email))
	if !loginLimiter.allow(attemptKey, 10, 15*time.Minute) {
		writeError(w, http.StatusTooManyRequests, "too many sign-in attempts; try again later")
		return
	}
	email, ok := normalizeEmail(request.Email)
	if !ok || request.Password == "" || len(request.Password) > 72 {
		writeError(w, http.StatusUnauthorized, "invalid email or password")
		return
	}
	var user authenticatedUser
	var passwordHash string
	err := database.QueryRow(r.Context(), `
		SELECT id, email, display_name, password_hash
		FROM users WHERE email = $1`,
		email,
	).Scan(&user.ID, &user.Email, &user.DisplayName, &passwordHash)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && bcrypt.CompareHashAndPassword([]byte(passwordHash), []byte(request.Password)) != nil) {
		writeError(w, http.StatusUnauthorized, "invalid email or password")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to sign in")
		return
	}
	loginLimiter.clear(attemptKey)
	issueSession(w, r, user)
}

func meHandler(w http.ResponseWriter, r *http.Request) {
	cookie, err := r.Cookie(sessionCookieName)
	if err != nil || cookie.Value == "" {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	var user authenticatedUser
	err = database.QueryRow(r.Context(), `
		SELECT users.id, users.email, users.display_name, user_sessions.csrf_token
		FROM user_sessions
		JOIN users ON users.id = user_sessions.user_id
		WHERE user_sessions.token_hash = $1 AND user_sessions.expires_at > NOW()`,
		hashToken(cookie.Value),
	).Scan(&user.ID, &user.Email, &user.DisplayName, &user.CSRFToken)
	if errors.Is(err, pgx.ErrNoRows) {
		clearSessionCookie(w)
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load account")
		return
	}
	writeJSON(w, http.StatusOK, user)
}

func logoutHandler(w http.ResponseWriter, r *http.Request) {
	user, ok := userFromRequest(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "authentication required")
		return
	}
	cookie, _ := r.Cookie(sessionCookieName)
	if _, err := database.Exec(r.Context(), `DELETE FROM user_sessions WHERE user_id = $1 AND token_hash = $2`, user.ID, hashToken(cookie.Value)); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to sign out")
		return
	}
	clearSessionCookie(w)
	w.WriteHeader(http.StatusNoContent)
}

func issueSession(w http.ResponseWriter, r *http.Request, user authenticatedUser) {
	token, err := randomToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create session")
		return
	}
	csrfToken, err := randomToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create session")
		return
	}
	_, err = database.Exec(r.Context(), `
		INSERT INTO user_sessions (user_id, token_hash, csrf_token, expires_at)
		VALUES ($1, $2, $3, $4)`,
		user.ID, hashToken(token), csrfToken, time.Now().Add(sessionDuration),
	)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create session")
		return
	}
	user.CSRFToken = csrfToken
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookieName, Value: token, Path: "/", HttpOnly: true,
		Secure: cookieSecure(), SameSite: http.SameSiteLaxMode,
		Expires: time.Now().Add(sessionDuration), MaxAge: int(sessionDuration.Seconds()),
	})
	writeJSON(w, http.StatusOK, user)
}

func clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name: sessionCookieName, Value: "", Path: "/", HttpOnly: true,
		Secure: cookieSecure(), SameSite: http.SameSiteLaxMode,
		MaxAge: -1, Expires: time.Unix(1, 0),
	})
}

func normalizeEmail(value string) (string, bool) {
	email := strings.ToLower(strings.TrimSpace(value))
	parsed, err := mail.ParseAddress(email)
	return email, err == nil && parsed.Address == email && len(email) <= 254
}

func randomToken() (string, error) {
	token := make([]byte, 32)
	if _, err := rand.Read(token); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(token), nil
}

func hashToken(token string) string {
	digest := sha256.Sum256([]byte(token))
	return hex.EncodeToString(digest[:])
}

func remoteAddress(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func cookieSecure() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv("APP_ENV")), "production") ||
		strings.EqualFold(strings.TrimSpace(os.Getenv("COOKIE_SECURE")), "true")
}
