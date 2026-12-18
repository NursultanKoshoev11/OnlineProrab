package httpapi

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestLoginAlerts(t *testing.T) {
	for _, code := range []int{0, 200, 202, 400, 401, 403, 429} {
		if got := loginAlertMessage("запрос кода", code, true); got != "" {
			t.Fatalf("unexpected alert for %d", code)
		}
	}
	for _, tt := range []struct {
		step   string
		status int
		review bool
		want   string
	}{
		{"запрос кода", 503, true, "режим проверки"},
		{"запрос кода", 503, false, "лимиты SMS"},
		{"запрос кода", 502, false, "Провайдер"},
		{"проверка кода", 503, true, "проверка кода"},
		{"обновление сессии", 500, false, "HTTP 500"},
	} {
		if got := loginAlertMessage(tt.step, tt.status, tt.review); !strings.Contains(got, tt.want) {
			t.Fatalf("unexpected alert %q", got)
		}
	}
}

func TestLoginAlertsCollapseConcurrentFailures(t *testing.T) {
	var a loginAlerts
	now := time.Now()
	var n atomic.Int32
	var wg sync.WaitGroup
	for range 40 {
		wg.Go(func() {
			if a.reserve("failure", now) {
				n.Add(1)
			}
		})
	}
	wg.Wait()
	if n.Load() != 1 || !a.reserve("another failure", now) || !a.reserve("failure", now.Add(15*time.Minute)) {
		t.Fatal("expected one alert per failure per cooldown")
	}
}
