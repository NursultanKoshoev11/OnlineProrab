package watchdog

import (
	"context"
	"strings"
	"testing"
	"time"
)

// fakeClock lets the alert tests move time without sleeping.
type fakeClock struct{ at time.Time }

func (c *fakeClock) now() time.Time      { return c.at }
func (c *fakeClock) add(d time.Duration) { c.at = c.at.Add(d) }

type captureNotifier struct{ sent []string }

func (n *captureNotifier) Send(_ context.Context, text string) error {
	n.sent = append(n.sent, text)
	return nil
}

func failing(name, detail string) []Status {
	return []Status{{Name: name, OK: false, Detail: detail}}
}

func healthy(name, detail string) []Status {
	return []Status{{Name: name, OK: true, Detail: detail}}
}

func TestMonitorWaitsForTheSecondFailureBeforeAlerting(t *testing.T) {
	clock := &fakeClock{at: time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)}
	m := &Monitor{FailuresBeforeAlert: 2, Now: clock.now}

	if broke, fixed := m.record(failing("API", "500")); len(broke) != 0 || len(fixed) != 0 {
		t.Fatalf("a single failure must stay quiet, got broke=%v fixed=%v", broke, fixed)
	}

	clock.add(time.Minute)
	broke, _ := m.record(failing("API", "500"))
	if len(broke) != 1 {
		t.Fatalf("want one alert on the second failure, got %v", broke)
	}
	if !strings.Contains(broke[0], "API") || !strings.Contains(broke[0], "Сломалось") {
		t.Fatalf("alert does not name what broke: %q", broke[0])
	}

	// A third failure must not alert again straight away.
	clock.add(time.Minute)
	if broke, _ := m.record(failing("API", "500")); len(broke) != 0 {
		t.Fatalf("want no repeated alert one minute later, got %v", broke)
	}
}

func TestMonitorRemindsAfterRepeatInterval(t *testing.T) {
	clock := &fakeClock{at: time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)}
	m := &Monitor{FailuresBeforeAlert: 1, Repeat: 6 * time.Hour, Now: clock.now}

	if broke, _ := m.record(failing("Диск", "занято 95%")); len(broke) != 1 {
		t.Fatalf("want the first alert, got %v", broke)
	}
	clock.add(5 * time.Hour)
	if broke, _ := m.record(failing("Диск", "занято 95%")); len(broke) != 0 {
		t.Fatalf("want silence before the repeat interval, got %v", broke)
	}
	clock.add(2 * time.Hour)
	broke, _ := m.record(failing("Диск", "занято 95%"))
	if len(broke) != 1 || !strings.Contains(broke[0], "Всё ещё сломано") {
		t.Fatalf("want a reminder after the repeat interval, got %v", broke)
	}
}

func TestMonitorReportsRecoveryOnlyAfterAnAlert(t *testing.T) {
	clock := &fakeClock{at: time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)}
	m := &Monitor{FailuresBeforeAlert: 2, Now: clock.now}

	// Failure that never reached the threshold: recovery must stay quiet,
	// otherwise a single blip produces a confusing "fixed" message.
	m.record(failing("Сайт", "timeout"))
	if _, fixed := m.record(healthy("Сайт", "200")); len(fixed) != 0 {
		t.Fatalf("want no recovery message for an unreported blip, got %v", fixed)
	}

	m.record(failing("Сайт", "timeout"))
	clock.add(time.Minute)
	m.record(failing("Сайт", "timeout"))
	clock.add(10 * time.Minute)
	_, fixed := m.record(healthy("Сайт", "200"))
	if len(fixed) != 1 || !strings.Contains(fixed[0], "Снова работает") {
		t.Fatalf("want a recovery message, got %v", fixed)
	}
	if !strings.Contains(fixed[0], "10 мин") {
		t.Fatalf("recovery message should say how long it was down: %q", fixed[0])
	}
}

func TestMonitorMuteSuppressesMessagesButKeepsState(t *testing.T) {
	clock := &fakeClock{at: time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)}
	m := &Monitor{FailuresBeforeAlert: 1, Now: clock.now}
	m.Mute(clock.at.Add(time.Hour))

	if broke, _ := m.record(failing("API", "500")); len(broke) != 0 {
		t.Fatalf("muted monitor must not send, got %v", broke)
	}
	if len(m.Failing()) != 1 {
		t.Fatalf("muted monitor must still know what is broken, got %v", m.Failing())
	}

	// Once the mute expires the problem is already firing, so only the
	// repeat path can speak — which is what an operator expects after /mute.
	clock.add(2 * time.Hour)
	m.Repeat = time.Hour
	broke, _ := m.record(failing("API", "500"))
	if len(broke) != 1 {
		t.Fatalf("want a reminder once the mute expired, got %v", broke)
	}
}

func TestMonitorRunOnceProbesAndSends(t *testing.T) {
	notifier := &captureNotifier{}
	m := &Monitor{
		FailuresBeforeAlert: 1,
		Notify:              notifier,
		Probes: []Prober{
			ProbeFunc{ProbeName: "Ок", Fn: func(context.Context) Status {
				return Status{Name: "Ок", OK: true, Detail: "fine"}
			}},
			ProbeFunc{ProbeName: "Плохо", Fn: func(context.Context) Status {
				return Status{Name: "Плохо", Detail: "broken"}
			}},
		},
	}

	results := m.RunOnce(context.Background())
	if len(results) != 2 {
		t.Fatalf("want two results, got %d", len(results))
	}
	if len(notifier.sent) != 1 || !strings.Contains(notifier.sent[0], "Плохо") {
		t.Fatalf("want one alert about the broken probe, got %v", notifier.sent)
	}

	last, at := m.Last()
	if len(last) != 2 || at.IsZero() {
		t.Fatalf("Last must remember the run, got %v at %v", last, at)
	}
}

func TestHumanDuration(t *testing.T) {
	cases := []struct {
		in   time.Duration
		want string
	}{
		{30 * time.Second, "30 сек"},
		{90 * time.Second, "2 мин"},
		{45 * time.Minute, "45 мин"},
		{3 * time.Hour, "3 ч"},
		{25 * time.Hour, "25 ч"},
		{90 * time.Minute, "1 ч 30 мин"},
	}
	for _, c := range cases {
		if got := humanDuration(c.in); got != c.want {
			t.Errorf("humanDuration(%v) = %q, want %q", c.in, got, c.want)
		}
	}
}
