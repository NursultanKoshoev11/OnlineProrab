package watchdog

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// fakeRow answers one scalar query, or fails.
type fakeRow struct {
	value any
	err   error
}

func (r fakeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if len(dest) != 1 {
		return errors.New("fakeRow expects exactly one destination")
	}
	switch d := dest[0].(type) {
	case *int:
		v, ok := r.value.(int64)
		if !ok {
			return errors.New("fakeRow: not an int")
		}
		*d = int(v)
	case *int64:
		v, ok := r.value.(int64)
		if !ok {
			return errors.New("fakeRow: not an int64")
		}
		*d = v
	case *float64:
		v, ok := r.value.(float64)
		if !ok {
			return errors.New("fakeRow: not a float64")
		}
		*d = v
	default:
		return errors.New("fakeRow: unsupported destination")
	}
	return nil
}

// fakeDB answers every count with the same number, which is enough to see
// whether the report is assembled and formatted.
type fakeDB struct {
	pingErr error
	count   int64
	amount  float64
	rowErr  error
	queries []string
}

func (db *fakeDB) Ping(context.Context) error { return db.pingErr }

func (db *fakeDB) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	db.queries = append(db.queries, sql)
	if db.rowErr != nil {
		return fakeRow{err: db.rowErr}
	}
	if strings.Contains(sql, "sum(amount)") {
		return fakeRow{value: db.amount}
	}
	return fakeRow{value: db.count}
}

func botFixture(t *testing.T, probes ...Prober) (*Bot, *fakeClock) {
	t.Helper()
	clock := &fakeClock{at: time.Date(2026, 12, 6, 9, 30, 0, 0, time.UTC)}
	monitor := &Monitor{Probes: probes, FailuresBeforeAlert: 1, Now: clock.now}
	bot := &Bot{
		Telegram:      &Telegram{Token: "t", ChatID: "777"},
		Monitor:       monitor,
		DB:            &fakeDB{count: 3, amount: 1500},
		AllowedChatID: "777",
		Now:           clock.now,
	}
	return bot, clock
}

func message(chatID int64, text string) Update {
	u := Update{UpdateID: 1}
	u.Message = &struct {
		MessageID int64 `json:"message_id"`
		From      *struct {
			ID        int64  `json:"id"`
			FirstName string `json:"first_name"`
			Username  string `json:"username"`
		} `json:"from"`
		Chat *struct {
			ID int64 `json:"id"`
		} `json:"chat"`
		Text string `json:"text"`
	}{Text: text}
	u.Message.Chat = &struct {
		ID int64 `json:"id"`
	}{ID: chatID}
	return u
}

func TestBotIgnoresOtherChats(t *testing.T) {
	bot, _ := botFixture(t)
	if reply, ok := bot.Handle(context.Background(), message(12345, "/status")); ok {
		t.Fatalf("a stranger's chat must get no answer, got %q", reply)
	}
}

func TestBotIgnoresPlainText(t *testing.T) {
	bot, _ := botFixture(t)
	if reply, ok := bot.Handle(context.Background(), message(777, "привет, как дела")); ok {
		t.Fatalf("ordinary chatter must not be answered, got %q", reply)
	}
}

func TestBotAnswersHelp(t *testing.T) {
	bot, _ := botFixture(t)
	reply, ok := bot.Handle(context.Background(), message(777, "/start"))
	if !ok || !strings.Contains(reply, "/status") || !strings.Contains(reply, "/mute") {
		t.Fatalf("help must list the commands, got ok=%v reply=%q", ok, reply)
	}
}

func TestBotStripsTheBotNameFromCommands(t *testing.T) {
	bot, _ := botFixture(t)
	reply, ok := bot.Handle(context.Background(), message(777, "/help@stroy_watchdog_bot"))
	if !ok || !strings.Contains(reply, "/status") {
		t.Fatalf("a group-style command must still work, got ok=%v reply=%q", ok, reply)
	}
}

func TestBotStatusListsProblemsFirst(t *testing.T) {
	good := ProbeFunc{ProbeName: "Сайт", Fn: func(context.Context) Status {
		return Status{Name: "Сайт", OK: true, Detail: "200 за 80 мс"}
	}}
	bad := ProbeFunc{ProbeName: "API", Fn: func(context.Context) Status {
		return Status{Name: "API", Detail: "соединение отклонено"}
	}}
	bot, _ := botFixture(t, good, bad)

	reply, ok := bot.Handle(context.Background(), message(777, "/status"))
	if !ok {
		t.Fatal("/status must be answered")
	}
	if !strings.Contains(reply, "Проблем: 1") {
		t.Fatalf("status must count the problems: %q", reply)
	}
	if strings.Index(reply, "API") > strings.Index(reply, "Сайт") {
		t.Fatalf("the broken check must come first: %q", reply)
	}
}

func TestBotStatusSaysEverythingWorks(t *testing.T) {
	bot, _ := botFixture(t, ProbeFunc{ProbeName: "API", Fn: func(context.Context) Status {
		return Status{Name: "API", OK: true, Detail: "200"}
	}})
	reply, _ := bot.Handle(context.Background(), message(777, "/status"))
	if !strings.Contains(reply, "Всё работает") {
		t.Fatalf("want the all-clear, got %q", reply)
	}
}

func TestBotMuteAndUnmute(t *testing.T) {
	bot, clock := botFixture(t)

	reply, ok := bot.Handle(context.Background(), message(777, "/mute 2h"))
	if !ok || !strings.Contains(reply, "Молчу") {
		t.Fatalf("mute must confirm, got %q", reply)
	}
	until := bot.Monitor.MutedUntil()
	if want := clock.at.Add(2 * time.Hour); !until.Equal(want) {
		t.Fatalf("muted until %v, want %v", until, want)
	}

	if _, ok := bot.Handle(context.Background(), message(777, "/unmute")); !ok {
		t.Fatal("unmute must be answered")
	}
	if !bot.Monitor.MutedUntil().IsZero() {
		t.Fatalf("unmute must clear the mute, still %v", bot.Monitor.MutedUntil())
	}
}

func TestBotMuteRejectsNonsense(t *testing.T) {
	bot, _ := botFixture(t)
	reply, _ := bot.Handle(context.Background(), message(777, "/mute навсегда"))
	if !strings.Contains(reply, "Не понял") {
		t.Fatalf("want a readable complaint, got %q", reply)
	}
	if !bot.Monitor.MutedUntil().IsZero() {
		t.Fatal("a rejected mute must not silence anything")
	}
}

func TestBotUnknownCommandPointsAtHelp(t *testing.T) {
	bot, _ := botFixture(t)
	reply, ok := bot.Handle(context.Background(), message(777, "/deploy"))
	if !ok || !strings.Contains(reply, "/help") {
		t.Fatalf("want a pointer to /help, got ok=%v reply=%q", ok, reply)
	}
}

func TestBotStatsRendersTheReport(t *testing.T) {
	bot, _ := botFixture(t)
	reply, ok := bot.Handle(context.Background(), message(777, "/stats"))
	if !ok {
		t.Fatal("/stats must be answered")
	}
	for _, want := range []string{"Люди", "Объекты", "Расходы", "Подписки"} {
		if !strings.Contains(reply, want) {
			t.Fatalf("report is missing the %q section: %q", want, reply)
		}
	}
}

func TestBotContainersReport(t *testing.T) {
	server := dockerServer(t, `[
		{"Names":["/stroy-api"],"State":"running","Status":"Up 5 days (healthy)"},
		{"Names":["/stroy-caddy"],"State":"exited","Status":"Exited (1) 2 minutes ago"}
	]`)
	bot, _ := botFixture(t)
	bot.Docker = &DockerProbe{BaseURL: server.URL, Client: server.Client()}

	reply, ok := bot.Handle(context.Background(), message(777, "/containers"))
	if !ok {
		t.Fatal("/containers must be answered")
	}
	if !strings.Contains(reply, "stroy-api") || !strings.Contains(reply, "stroy-caddy") {
		t.Fatalf("every container must be listed: %q", reply)
	}
	if !strings.Contains(reply, "❌") || !strings.Contains(reply, "✅") {
		t.Fatalf("the report must mark state: %q", reply)
	}
}

func TestBotContainersWithoutDocker(t *testing.T) {
	bot, _ := botFixture(t)
	reply, _ := bot.Handle(context.Background(), message(777, "/containers"))
	if !strings.Contains(reply, "Docker") {
		t.Fatalf("want an explanation, got %q", reply)
	}
}

func TestBotContainersReportsADockerError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	bot, _ := botFixture(t)
	bot.Docker = &DockerProbe{BaseURL: server.URL, Client: server.Client()}
	reply, _ := bot.Handle(context.Background(), message(777, "/containers"))
	if !strings.Contains(reply, "Не удалось опросить Docker") {
		t.Fatalf("want the failure explained, got %q", reply)
	}
}

func TestBotAnswersEveryChatWhenNoneIsPinned(t *testing.T) {
	bot, _ := botFixture(t)
	bot.AllowedChatID = ""
	if _, ok := bot.Handle(context.Background(), message(999, "/help")); !ok {
		t.Fatal("without a pinned chat the bot should answer where it is asked")
	}
}

func TestParseMuteDuration(t *testing.T) {
	cases := []struct {
		in      string
		want    time.Duration
		wantErr bool
	}{
		{"", time.Hour, false},
		{"30m", 30 * time.Minute, false},
		{"2h", 2 * time.Hour, false},
		{"1d", 24 * time.Hour, false},
		{"45", 45 * time.Minute, false},
		{"0", 0, true},
		{"-2h", 0, true},
		{"навсегда", 0, true},
	}
	for _, c := range cases {
		got, err := parseMuteDuration(c.in)
		if c.wantErr {
			if err == nil {
				t.Errorf("parseMuteDuration(%q) = %v, want an error", c.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("parseMuteDuration(%q) failed: %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("parseMuteDuration(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}

func TestDatabaseProbeReportsAFailedPing(t *testing.T) {
	probe := DatabaseProbe{DB: &fakeDB{pingErr: errors.New("connection refused")}}
	res := probe.Probe(context.Background())
	if res.OK || !strings.Contains(res.Detail, "connection refused") {
		t.Fatalf("want the ping failure reported, got %+v", res)
	}
}

func TestDatabaseProbePassesAndCountsConnections(t *testing.T) {
	probe := DatabaseProbe{DB: &fakeDB{count: 11}}
	res := probe.Probe(context.Background())
	if !res.OK {
		t.Fatalf("a healthy database must pass, got %+v", res)
	}
	if !strings.Contains(res.Detail, "11") {
		t.Fatalf("detail should carry the connection count: %q", res.Detail)
	}
}

func TestStatsReportsBrokenQueries(t *testing.T) {
	stats := CollectStats(context.Background(), &fakeDB{rowErr: errors.New("relation does not exist")})
	if len(stats.Problems) == 0 {
		t.Fatal("a failing query must be reported, not hidden behind zeros")
	}
	text := stats.Format(time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC))
	if !strings.Contains(text, "relation does not exist") {
		t.Fatalf("the report must admit what failed: %q", text)
	}
}

func TestStatsWithoutADatabase(t *testing.T) {
	stats := CollectStats(context.Background(), nil)
	if len(stats.Problems) != 1 {
		t.Fatalf("want one problem, got %v", stats.Problems)
	}
}

func TestBotStopsPollingWhenAnotherBotOwnsTheToken(t *testing.T) {
	// Telegram hands a token's updates to one reader. Fighting over them
	// would break the other bot, so the loop has to give up.
	// The handler runs on the server's own goroutine, so the count has to be
	// atomic: the test reads it while a request may still be in flight.
	var polls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		polls.Add(1)
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"ok":false,"error_code":409,"description":"Conflict: terminated by other getUpdates request"}`))
	}))
	defer server.Close()

	bot, _ := botFixture(t)
	bot.Telegram = &Telegram{Token: "t", ChatID: "777", BaseURL: server.URL, HTTP: server.Client()}
	bot.RetryAfter = time.Millisecond

	done := make(chan struct{})
	go func() {
		bot.Run(context.Background())
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run kept retrying a conflict instead of giving up")
	}
	if attempts := polls.Load(); attempts > conflictsBeforeGivingUp {
		t.Fatalf("want at most %d attempts, got %d", conflictsBeforeGivingUp, attempts)
	}
}

func TestBotKeepsRetryingOrdinaryFailures(t *testing.T) {
	// The handler runs on the server's own goroutine, so the count has to be
	// atomic: the test reads it while a request may still be in flight.
	var polls atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		polls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	bot, _ := botFixture(t)
	bot.Telegram = &Telegram{Token: "t", ChatID: "777", BaseURL: server.URL, HTTP: server.Client()}
	bot.RetryAfter = time.Millisecond

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	bot.Run(ctx)

	if attempts := polls.Load(); attempts <= conflictsBeforeGivingUp {
		t.Fatalf("a server error is not a conflict and must be retried, got %d attempts", attempts)
	}
}

func TestIsConflict(t *testing.T) {
	if !isConflict(errors.New("telegram ответил 409: Conflict")) {
		t.Fatal("a 409 must be recognised")
	}
	if isConflict(errors.New("telegram ответил 500")) || isConflict(nil) {
		t.Fatal("only a 409 is a conflict")
	}
}
