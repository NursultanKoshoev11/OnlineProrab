package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/NursultanKoshoev11/OnlineProrab/backend/internal/notifications"
)

type realtimeEvent struct {
	ID         string `json:"id"`
	ProjectID  string `json:"project_id"`
	EntityType string `json:"entity_type"`
	EntityID   string `json:"entity_id,omitempty"`
	Action     string `json:"action"`
	CreatedAt  string `json:"created_at"`
}

type realtimeSubscriber struct {
	userID    string
	projectID string
	events    chan []byte
}

type realtimeHub struct {
	mu          sync.RWMutex
	nextID      uint64
	subscribers map[uint64]*realtimeSubscriber
}

const (
	// Process-wide ceiling on live SSE streams. At 256 the 257th user got a
	// 429 and the app then retried forever, so the cap has to sit well above
	// any plausible number of people working at once. A stream costs a
	// goroutine, a 32-slot channel and the connection's buffers — tens of
	// kilobytes — so this ceiling is tens of megabytes on a 2 GB host, and it
	// is a limit rather than an allocation.
	maxRealtimeConnections        = 1024
	maxRealtimeConnectionsPerUser = 8
)

var projectRealtime = realtimeHub{
	subscribers: make(map[uint64]*realtimeSubscriber),
}

func (h *realtimeHub) subscribe(userID, projectID string) (<-chan []byte, func(), bool) {
	h.mu.Lock()
	if len(h.subscribers) >= maxRealtimeConnections {
		h.mu.Unlock()
		slog.Warn("realtime_connection_cap_reached", "cap", maxRealtimeConnections)
		return nil, nil, false
	}
	if len(h.subscribers)*5 >= maxRealtimeConnections*4 {
		// Nothing said how close the process was to the ceiling until it was
		// hit, and being hit means live updates stop for whoever connects next.
		slog.Warn("realtime_connections_mostly_used", "live", len(h.subscribers), "cap", maxRealtimeConnections)
	}
	userConnections := 0
	for _, existing := range h.subscribers {
		if existing.userID == userID {
			userConnections++
		}
	}
	if userConnections >= maxRealtimeConnectionsPerUser {
		h.mu.Unlock()
		return nil, nil, false
	}
	id := atomic.AddUint64(&h.nextID, 1)
	subscriber := &realtimeSubscriber{
		userID: userID, projectID: projectID, events: make(chan []byte, 32),
	}
	h.subscribers[id] = subscriber
	h.mu.Unlock()

	var once sync.Once
	return subscriber.events, func() {
		once.Do(func() {
			h.mu.Lock()
			delete(h.subscribers, id)
			close(subscriber.events)
			h.mu.Unlock()
		})
	}, true
}

func (h *realtimeHub) publish(projectID string, userIDs map[string]struct{}, payload []byte) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, subscriber := range h.subscribers {
		if subscriber.projectID != "" && subscriber.projectID != projectID {
			continue
		}
		if _, ok := userIDs[subscriber.userID]; !ok {
			continue
		}
		select {
		case subscriber.events <- payload:
		default:
			slog.Warn("realtime_subscriber_backpressure", "project_id", projectID)
		}
	}
}

func publishProjectEvent(projectID, entityType, entityID, action string, extraUserIDs ...string) {
	publishProjectEventForActor(projectID, entityType, entityID, action, "", extraUserIDs...)
}

func publishProjectEventForActor(projectID, entityType, entityID, action, actorID string, extraUserIDs ...string) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" || appState.DB == nil || appState.DB.Pool == nil {
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	rows, err := appState.DB.Pool.Query(ctx,
		"SELECT user_id::text FROM project_members WHERE project_id = $1", projectID)
	if err != nil {
		slog.Error("realtime_membership_lookup_failed", "project_id", projectID, "error", err)
		return
	}
	defer rows.Close()

	userIDs := make(map[string]struct{})
	for rows.Next() {
		var userID string
		if rows.Scan(&userID) == nil {
			userIDs[userID] = struct{}{}
		}
	}
	if err := rows.Err(); err != nil {
		slog.Error("realtime_membership_rows_failed", "project_id", projectID, "error", err)
		return
	}
	for _, userID := range extraUserIDs {
		if userID != "" {
			userIDs[userID] = struct{}{}
		}
	}
	event := realtimeEvent{
		ID:         fmt.Sprintf("%d", time.Now().UTC().UnixNano()),
		ProjectID:  projectID,
		EntityType: entityType,
		EntityID:   entityID,
		Action:     action,
		CreatedAt:  time.Now().UTC().Format(time.RFC3339Nano),
	}
	payload, err := json.Marshal(event)
	if err != nil {
		slog.Error("realtime_event_marshal_failed", "project_id", projectID, "error", err)
		return
	}
	projectRealtime.publish(projectID, userIDs, payload)
	if entityType == "cost_item" && action == "created" && appState.PushSender != nil {
		// Push delivery must not add provider latency to the cost-item response.
		go func() {
			lookupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			notifyProjectMembers(lookupCtx, projectID, userIDs, actorID, entityID)
		}()
	}
}

func notifyProjectMembers(ctx context.Context, projectID string, userIDs map[string]struct{}, actorID, entityID string) {
	ids := make([]string, 0, len(userIDs))
	for userID := range userIDs {
		if userID != "" && userID != actorID {
			ids = append(ids, userID)
		}
	}
	if len(ids) == 0 {
		return
	}
	rows, err := appState.DB.Pool.Query(ctx, `SELECT token, target_type, platform FROM push_tokens WHERE user_id = ANY($1::uuid[])`, ids)
	if err != nil {
		slog.Error("push_token_lookup_failed", "project_id", projectID, "error", err)
		return
	}
	defer rows.Close()
	targets := make([]notifications.Target, 0)
	phones := make(map[string]int, 2)
	for rows.Next() {
		var target notifications.Target
		var platform string
		if rows.Scan(&target.ID, &target.Type, &platform) == nil {
			targets = append(targets, target)
			phones[platform]++
		}
	}
	if err := rows.Err(); err != nil || len(targets) == 0 {
		return
	}
	title, body := costItemPushMessage(ctx, projectID, entityID)
	pushCtx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	err = appState.PushSender.Send(pushCtx, targets, title, body, map[string]string{
		"type":         "cost_item_created",
		"project_id":   projectID,
		"cost_item_id": entityID,
		"click_action": "OPEN_PROJECT_EXPENSES",
	})
	if err == nil {
		// Without this line a delivered notification left no trace at all:
		// only failures were written, so an empty log read the same whether
		// every phone had been reached or nothing had ever been sent. The
		// platform counts answer the question that then follows — whether
		// Android phones are reached, or only iPhones ever register.
		slog.Info("push_sent",
			"project_id", projectID,
			"delivered", len(targets),
			"ios", phones["ios"],
			"android", phones["android"],
		)
		return
	}
	var sendErr *notifications.SendError
	if errors.As(err, &sendErr) {
		forgetUnregisteredPushTargets(sendErr.Unregistered)
		delivered := len(targets) - len(sendErr.Errors)
		if len(sendErr.Errors) == len(sendErr.Unregistered) {
			// Only stale installations failed; every live device was reached.
			slog.Info("push_unregistered_targets_removed",
				"project_id", projectID,
				"count", len(sendErr.Unregistered),
				"delivered", delivered,
			)
			return
		}
		slog.Error("firebase_push_notification_failed",
			"project_id", projectID,
			"delivered", delivered,
			"failed", len(sendErr.Errors),
			"error", err,
		)
		return
	}
	slog.Error("firebase_push_notification_failed", "project_id", projectID, "error", err)
}

// forgetUnregisteredPushTargets deletes installations FCM reported as gone so
// later notifications do not keep retrying them.
func forgetUnregisteredPushTargets(targets []notifications.Target) {
	if len(targets) == 0 || appState.DB == nil || appState.DB.Pool == nil {
		return
	}
	ids := make([]string, 0, len(targets))
	for _, target := range targets {
		ids = append(ids, target.ID)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := appState.DB.Pool.Exec(ctx, `DELETE FROM push_tokens WHERE token = ANY($1::text[])`, ids); err != nil {
		slog.Error("push_unregistered_cleanup_failed", "count", len(ids), "error", err)
	}
}

type costItemPushDetails struct {
	ActorName string
	Title     string
	Amount    float64
	Currency  string
}

func costItemPushMessage(ctx context.Context, projectID, entityID string) (string, string) {
	const fallbackTitle = "Новый расход"
	const fallbackBody = "В проект добавлен новый расход."

	detailsCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	var details costItemPushDetails
	err := appState.DB.Pool.QueryRow(detailsCtx, `
		SELECT COALESCE(NULLIF(u.name, ''), NULLIF(u.phone, ''), 'Участник проекта'),
		       c.title, c.amount::float8, COALESCE(NULLIF(c.currency, ''), 'KGS')
		FROM cost_items c
		LEFT JOIN users u ON u.id = c.created_by
		WHERE c.id = $1 AND c.project_id = $2 AND c.deleted_at IS NULL
	`, entityID, projectID).Scan(&details.ActorName, &details.Title, &details.Amount, &details.Currency)
	if err != nil {
		slog.Warn("push_notification_details_lookup_failed", "project_id", projectID, "cost_item_id", entityID, "error", err)
		return fallbackTitle, fallbackBody
	}

	actor := sanitizeNotificationText(details.ActorName, "Участник проекта")
	expense := sanitizeNotificationText(details.Title, "Расход")
	unit := notificationCurrency(details.Currency)
	body := fmt.Sprintf("%s добавил расход «%s» на %s %s", actor, expense, formatNotificationAmount(details.Amount), unit)
	return fallbackTitle, body
}

func sanitizeNotificationText(value, fallback string) string {
	value = strings.Join(strings.Fields(strings.TrimSpace(value)), " ")
	if value == "" {
		return fallback
	}
	runes := []rune(value)
	const maxLength = 96
	if len(runes) > maxLength {
		return string(runes[:maxLength-1]) + "…"
	}
	return value
}

func formatNotificationAmount(amount float64) string {
	value := fmt.Sprintf("%.2f", amount)
	parts := strings.SplitN(value, ".", 2)
	integer := parts[0]
	for index := len(integer) - 3; index > 0; index -= 3 {
		integer = integer[:index] + " " + integer[index:]
	}
	if len(parts) == 1 {
		return integer
	}
	fraction := strings.TrimRight(parts[1], "0")
	if fraction == "" {
		return integer
	}
	return integer + "," + fraction
}

func notificationCurrency(currency string) string {
	switch strings.ToUpper(strings.TrimSpace(currency)) {
	case "", "KGS":
		return "сом"
	default:
		return strings.ToUpper(strings.TrimSpace(currency))
	}
}

func RealtimeEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		Error(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	userID := userIDFromContext(r.Context())
	projectID := strings.TrimSpace(r.URL.Query().Get("project_id"))
	if projectID != "" && !canAccessProject(r.Context(), userID, projectID) {
		Error(w, http.StatusForbidden, "project access denied")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		Error(w, http.StatusInternalServerError, "streaming is not supported")
		return
	}
	events, unsubscribe, ok := projectRealtime.subscribe(userID, projectID)
	if !ok {
		w.Header().Set("Retry-After", "10")
		Error(w, http.StatusTooManyRequests, "too many realtime connections")
		return
	}
	defer unsubscribe()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache, no-store")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	// The server-wide WriteTimeout would cut every stream after 30s and drop
	// events published while the client reconnects. Extend the deadline before
	// each write instead, so only a stalled client is disconnected.
	controller := http.NewResponseController(w)
	send := func(format string, args ...any) bool {
		if err := controller.SetWriteDeadline(time.Now().Add(realtimeWriteTimeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
			return false
		}
		if _, err := fmt.Fprintf(w, format, args...); err != nil {
			return false
		}
		flusher.Flush()
		return true
	}

	w.WriteHeader(http.StatusOK)
	if !send("retry: 2000\n\n") {
		return
	}

	keepAlive := time.NewTicker(realtimeKeepAliveInterval)
	defer keepAlive.Stop()
	// A stream outlives the access token that opened it; close it once the
	// session is revoked (logout, account deletion) or project access is lost.
	recheck := time.NewTicker(realtimeSessionRecheckInterval)
	defer recheck.Stop()
	sessionID := sessionIDFromContext(r.Context())
	for {
		select {
		case <-r.Context().Done():
			return
		case <-recheck.C:
			if !realtimeAccessStillValid(r.Context(), userID, sessionID, projectID) {
				return
			}
		case payload, ok := <-events:
			if !ok {
				return
			}
			if !send("event: change\ndata: %s\n\n", payload) {
				return
			}
		case <-keepAlive.C:
			if !send(": keep-alive\n\n") {
				return
			}
		}
	}
}

// realtimeAccessStillValid reports whether an open stream may keep running.
// Database errors keep the stream: a brief outage must not drop every client.
func realtimeAccessStillValid(parent context.Context, userID, sessionID, projectID string) bool {
	if appState.DB == nil || appState.DB.Pool == nil || sessionID == "" {
		return true
	}
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	var active bool
	err := appState.DB.Pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM refresh_sessions
			WHERE id = $1::uuid AND user_id = $2::uuid
			  AND revoked_at IS NULL AND expires_at > now()
		)
	`, sessionID, userID).Scan(&active)
	if err != nil {
		return true
	}
	if !active {
		return false
	}
	return projectID == "" || canAccessProject(ctx, userID, projectID)
}

// Variables so tests can shorten them.
var (
	realtimeSessionRecheckInterval = 5 * time.Minute
	realtimeKeepAliveInterval      = 20 * time.Second
	realtimeWriteTimeout           = 30 * time.Second
)
