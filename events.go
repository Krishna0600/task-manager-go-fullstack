package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

const projectEventChannel = "taskmanager_project_events"

type projectEvent struct {
	ProjectID  int64  `json:"project_id"`
	EntityType string `json:"entity_type"`
	EntityID   int64  `json:"entity_id"`
	Action     string `json:"action"`
}

type eventHub struct {
	mu          sync.Mutex
	subscribers map[int64]map[chan projectEvent]struct{}
}

var events = eventHub{subscribers: make(map[int64]map[chan projectEvent]struct{})}

func startProjectEventListener(ctx context.Context) {
	go func() {
		for ctx.Err() == nil {
			connection, err := database.Acquire(ctx)
			if err != nil {
				if ctx.Err() == nil {
					slog.Error("failed to acquire PostgreSQL event listener", "error", err)
				}
				waitForEventListenerRetry(ctx)
				continue
			}
			_, err = connection.Exec(ctx, "LISTEN "+projectEventChannel)
			if err != nil {
				slog.Error("failed to subscribe to PostgreSQL project events", "error", err)
				connection.Release()
				waitForEventListenerRetry(ctx)
				continue
			}
			for ctx.Err() == nil {
				notification, err := connection.Conn().WaitForNotification(ctx)
				if err != nil {
					if ctx.Err() == nil {
						slog.Error("PostgreSQL project event listener disconnected", "error", err)
					}
					break
				}
				var event projectEvent
				if err := json.Unmarshal([]byte(notification.Payload), &event); err != nil {
					slog.Error("received invalid project event notification", "error", err)
					continue
				}
				events.publish(event)
			}
			connection.Release()
			waitForEventListenerRetry(ctx)
		}
	}()
}

func waitForEventListenerRetry(ctx context.Context) {
	timer := time.NewTimer(time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

func (hub *eventHub) subscribe(projectID int64) (<-chan projectEvent, func()) {
	channel := make(chan projectEvent, 1)
	hub.mu.Lock()
	if hub.subscribers[projectID] == nil {
		hub.subscribers[projectID] = make(map[chan projectEvent]struct{})
	}
	hub.subscribers[projectID][channel] = struct{}{}
	hub.mu.Unlock()
	return channel, func() {
		hub.mu.Lock()
		delete(hub.subscribers[projectID], channel)
		if len(hub.subscribers[projectID]) == 0 {
			delete(hub.subscribers, projectID)
		}
		close(channel)
		hub.mu.Unlock()
	}
}

func (hub *eventHub) publish(event projectEvent) {
	hub.mu.Lock()
	defer hub.mu.Unlock()
	for channel := range hub.subscribers[event.ProjectID] {
		select {
		case channel <- event:
		default:
			select {
			case <-channel:
			default:
			}
			channel <- event
		}
	}
}

func projectEventsHandler(w http.ResponseWriter, r *http.Request, userID, projectID int64) {
	if r.Method != http.MethodGet {
		writeError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming is not supported")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-transform")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	channel, unsubscribe := events.subscribe(projectID)
	defer unsubscribe()
	_, _ = fmt.Fprintf(w, "event: connected\ndata: {\"project_id\":%d}\n\n", projectID)
	flusher.Flush()

	heartbeat := time.NewTicker(20 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case event, open := <-channel:
			if !open {
				return
			}
			payload, err := json.Marshal(event)
			if err != nil {
				continue
			}
			if _, err := fmt.Fprintf(w, "event: change\ndata: %s\n\n", payload); err != nil {
				return
			}
			flusher.Flush()
		case <-heartbeat.C:
			if _, err := projectRole(r.Context(), userID, projectID); err != nil {
				return
			}
			if _, err := fmt.Fprint(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
