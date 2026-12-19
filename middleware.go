package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"
)

const requestIDContextKey contextKey = "request-id"

var (
	httpRequestCount atomic.Uint64
	httpServerErrors atomic.Uint64
)

type responseCapture struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
	bytes       int
}

func (w *responseCapture) WriteHeader(status int) {
	if w.wroteHeader {
		return
	}
	w.status = status
	w.wroteHeader = true
	w.ResponseWriter.WriteHeader(status)
}

func (w *responseCapture) Write(body []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	count, err := w.ResponseWriter.Write(body)
	w.bytes += count
	return count, err
}

func (w *responseCapture) Flush() {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

func observabilityMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestID, err := randomToken()
		if err != nil {
			slog.Error("failed to create request ID", "error", err)
			writeError(w, http.StatusInternalServerError, "internal server error")
			return
		}
		w.Header().Set("X-Request-ID", requestID)
		r = r.WithContext(context.WithValue(r.Context(), requestIDContextKey, requestID))
		capture := &responseCapture{ResponseWriter: w, status: http.StatusOK}
		started := time.Now()
		defer func() {
			if recovered := recover(); recovered != nil {
				slog.Error("request panicked", "request_id", requestID, "panic", fmt.Sprint(recovered))
				if !capture.wroteHeader {
					writeError(capture, http.StatusInternalServerError, "internal server error")
				}
			}
			httpRequestCount.Add(1)
			if capture.status >= http.StatusInternalServerError {
				httpServerErrors.Add(1)
			}
			slog.Info("http request",
				"request_id", requestID,
				"method", r.Method,
				"path", r.URL.Path,
				"status", capture.status,
				"bytes", capture.bytes,
				"duration_ms", time.Since(started).Milliseconds(),
			)
		}()
		next.ServeHTTP(capture, r)
	})
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func metricsHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_, _ = fmt.Fprintf(w, "# TYPE taskmanager_http_requests_total counter\ntaskmanager_http_requests_total %d\n", httpRequestCount.Load())
	_, _ = fmt.Fprintf(w, "# TYPE taskmanager_http_5xx_total counter\ntaskmanager_http_5xx_total %d\n", httpServerErrors.Load())
}
