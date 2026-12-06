// Package watchdog watches the production stack and reports trouble to
// Telegram. It answers two questions the team could not answer before: "is
// anything broken right now" and "when did it break".
//
// A check that fails once is not news — a probe can lose a packet, a
// container can be restarting on purpose. The monitor therefore waits for
// FailuresBeforeAlert consecutive failures before it says anything, and it
// always says when the same check recovers, so a silent chat means a healthy
// stack rather than a dead watchdog.
package watchdog

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Status is the outcome of one probe.
type Status struct {
	// Name identifies the check across runs; the alert state is keyed by it.
	Name string
	// OK reports whether the thing being watched is in order.
	OK bool
	// Detail is one short human sentence, shown in alerts and in /status.
	Detail string
}

// Prober measures one aspect of the stack. A probe never returns an error:
// failing to measure is itself a result the operator wants to see, so it is
// reported as a Status with OK false.
type Prober interface {
	Name() string
	Probe(ctx context.Context) Status
}

// Notifier delivers a message to whoever is on call.
type Notifier interface {
	Send(ctx context.Context, text string) error
}

// ProbeFunc adapts a plain function to Prober.
type ProbeFunc struct {
	ProbeName string
	Fn        func(ctx context.Context) Status
}

// Name reports the check's identity.
func (p ProbeFunc) Name() string { return p.ProbeName }

// Probe runs the wrapped function.
func (p ProbeFunc) Probe(ctx context.Context) Status { return p.Fn(ctx) }

type alertState struct {
	failures     int
	firing       bool
	since        time.Time
	lastNotified time.Time
	detail       string
}

// Monitor runs every probe on a schedule and reports state changes.
type Monitor struct {
	Probes []Prober
	Notify Notifier

	// FailuresBeforeAlert is how many consecutive failures a check needs
	// before the monitor speaks. Zero means one failure is enough.
	FailuresBeforeAlert int
	// Repeat re-sends a reminder while a check stays broken. Zero never
	// repeats, so a long outage is announced once.
	Repeat time.Duration
	// Now exists so tests do not sleep.
	Now func() time.Time

	mu        sync.Mutex
	states    map[string]*alertState
	last      []Status
	lastRunAt time.Time
	mutedTill time.Time
}

func (m *Monitor) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

func (m *Monitor) failuresBeforeAlert() int {
	if m.FailuresBeforeAlert < 1 {
		return 1
	}
	return m.FailuresBeforeAlert
}

// Mute stops alerts until the given time. Recovery messages are held back
// too: someone who silenced the chat does not want it to light up again
// three minutes later.
func (m *Monitor) Mute(until time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.mutedTill = until
}

// MutedUntil reports when alerts resume, or the zero time when they are on.
func (m *Monitor) MutedUntil() time.Time {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.mutedTill.IsZero() || !m.mutedTill.After(m.now()) {
		return time.Time{}
	}
	return m.mutedTill
}

// Last returns the most recent round of results and when it was taken.
func (m *Monitor) Last() ([]Status, time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Status, len(m.last))
	copy(out, m.last)
	return out, m.lastRunAt
}

// Failing lists the checks that are currently alerting, oldest break first.
func (m *Monitor) Failing() []Status {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []Status
	for name, st := range m.states {
		if !st.firing {
			continue
		}
		out = append(out, Status{Name: name, OK: false, Detail: st.detail})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// RunOnce probes everything once and sends whatever messages the results
// call for. It returns the results so callers can answer /status without
// probing a second time.
func (m *Monitor) RunOnce(ctx context.Context) []Status {
	results := make([]Status, 0, len(m.Probes))
	for _, p := range m.Probes {
		results = append(results, p.Probe(ctx))
	}

	broke, fixed := m.record(results)
	for _, text := range broke {
		m.send(ctx, text)
	}
	for _, text := range fixed {
		m.send(ctx, text)
	}
	return results
}

// record updates the alert state and returns the messages to send. It is
// separate from RunOnce so the decision logic can be tested without a
// Notifier.
func (m *Monitor) record(results []Status) (broke, fixed []string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if m.states == nil {
		m.states = make(map[string]*alertState)
	}
	now := m.now()
	m.last = results
	m.lastRunAt = now
	muted := !m.mutedTill.IsZero() && m.mutedTill.After(now)

	for _, res := range results {
		st := m.states[res.Name]
		if st == nil {
			st = &alertState{}
			m.states[res.Name] = st
		}
		switch {
		case res.OK:
			wasFiring := st.firing
			downFor := now.Sub(st.since)
			st.failures = 0
			st.firing = false
			st.detail = res.Detail
			st.since = time.Time{}
			st.lastNotified = time.Time{}
			if wasFiring && !muted {
				fixed = append(fixed, recoveryMessage(res, downFor))
			}
		default:
			st.failures++
			st.detail = res.Detail
			if !st.firing && st.failures >= m.failuresBeforeAlert() {
				st.firing = true
				st.since = now
				st.lastNotified = now
				if !muted {
					broke = append(broke, alertMessage(res, st.failures))
				}
				continue
			}
			if st.firing && m.Repeat > 0 && now.Sub(st.lastNotified) >= m.Repeat {
				st.lastNotified = now
				if !muted {
					broke = append(broke, reminderMessage(res, now.Sub(st.since)))
				}
			}
		}
	}
	return broke, fixed
}

func (m *Monitor) send(ctx context.Context, text string) {
	if m.Notify == nil {
		return
	}
	_ = m.Notify.Send(ctx, text)
}

// Run probes on every tick until the context is cancelled. The first round
// happens immediately so a restart reports the current state instead of
// waiting out the interval.
func (m *Monitor) Run(ctx context.Context, every time.Duration) {
	if every <= 0 {
		every = time.Minute
	}
	ticker := time.NewTicker(every)
	defer ticker.Stop()

	m.RunOnce(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.RunOnce(ctx)
		}
	}
}

func alertMessage(res Status, failures int) string {
	var b strings.Builder
	b.WriteString("🔴 Сломалось: ")
	b.WriteString(res.Name)
	b.WriteString("\n")
	b.WriteString(res.Detail)
	if failures > 1 {
		fmt.Fprintf(&b, "\n\nПроверка не проходит %d %s подряд.", failures, timesWord(failures))
	}
	return b.String()
}

// timesWord picks the Russian form of "раз" for a count, so the alert reads
// like a sentence instead of a template.
func timesWord(n int) string {
	if n < 0 {
		n = -n
	}
	switch {
	case n%100 >= 11 && n%100 <= 14:
		return "раз"
	case n%10 == 1:
		return "раз"
	case n%10 >= 2 && n%10 <= 4:
		return "раза"
	default:
		return "раз"
	}
}

// containersWord picks the Russian form of "контейнер" for a count, so the report
// reads like a sentence rather than a template.
func containersWord(n int) string {
	if n < 0 {
		n = -n
	}
	switch {
	case n%100 >= 11 && n%100 <= 14:
		return "контейнеров"
	case n%10 == 1:
		return "контейнер"
	case n%10 >= 2 && n%10 <= 4:
		return "контейнера"
	default:
		return "контейнеров"
	}
}

func reminderMessage(res Status, down time.Duration) string {
	return fmt.Sprintf("🔴 Всё ещё сломано: %s\n%s\n\nНе работает уже %s.",
		res.Name, res.Detail, humanDuration(down))
}

func recoveryMessage(res Status, down time.Duration) string {
	if down > 0 {
		return fmt.Sprintf("🟢 Снова работает: %s\n%s\n\nБыло сломано %s.",
			res.Name, res.Detail, humanDuration(down))
	}
	return fmt.Sprintf("🟢 Снова работает: %s\n%s", res.Name, res.Detail)
}

// humanDuration renders a duration the way a person would say it out loud.
func humanDuration(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%d сек", int(d.Round(time.Second).Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%d мин", int(d.Round(time.Minute).Minutes()))
	}
	hours := int(d.Hours())
	minutes := int(d.Round(time.Minute).Minutes()) % 60
	if minutes == 0 {
		return fmt.Sprintf("%d ч", hours)
	}
	return fmt.Sprintf("%d ч %d мин", hours, minutes)
}
