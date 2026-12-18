package httpapi

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

// Only fixed route labels and HTTP status codes may enter the support chat.
// Never forward the request, an error string, a phone number or a login code.
type loginAlerts struct {
	mu   sync.Mutex
	next map[string]time.Time
}

func (a *loginAlerts) reserve(event string, now time.Time) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.next == nil {
		a.next = make(map[string]time.Time)
	}
	if now.Before(a.next[event]) {
		return false
	}
	a.next[event] = now.Add(15 * time.Minute)
	return true
}

func loginAlertMessage(step string, status int, reviewOnly bool) string {
	if status < 500 || status > 599 {
		return ""
	}
	if step == "запрос кода" {
		switch status {
		case http.StatusBadGateway:
			return "⚠️ STROY. Провайдер не смог доставить код входа. Проверьте баланс и доступность SMS."
		case http.StatusServiceUnavailable:
			if reviewOnly {
				return "⚠️ STROY. Запрос кода не выполнен (503). Включён режим проверки магазина, обычный вход по SMS отключён."
			}
			return "⚠️ STROY. Запрос кода не выполнен (503). Проверьте лимиты SMS и доступность сервиса входа."
		}
	}
	return fmt.Sprintf("⚠️ STROY. Ошибка входа на этапе «%s» (HTTP %d).", step, status)
}

func (a *loginAlerts) watch(step string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !appState.IsProduction || !telegramSupportConfigured() || r.Method != http.MethodPost {
			next(w, r)
			return
		}
		rec := &authStatusRecorder{ResponseWriter: w}
		next(rec, r)
		message := loginAlertMessage(step, rec.status, appState.ReviewOnlyMode)
		if message == "" || r.Context().Err() != nil || !a.reserve(message, time.Now()) {
			return
		}
		go func(status int) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := sendTelegramSupport(ctx, message); err != nil {
				slog.Warn("login_alert_delivery_failed", "status", status)
			}
		}(rec.status)
	}
}
