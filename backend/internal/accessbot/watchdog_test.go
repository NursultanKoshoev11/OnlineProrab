package accessbot

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestIsWatchdogCommand(t *testing.T) {
	for _, command := range []string{"server", "stats", "containers", "mute", "unmute"} {
		if !isWatchdogCommand(command) {
			t.Errorf("%q must be forwarded to the watchdog", command)
		}
	}
	// /status belongs to this bot: it reports a client's access.
	for _, command := range []string{"status", "grant", "revoke", "analytics", "id", ""} {
		if isWatchdogCommand(command) {
			t.Errorf("%q must stay with the access bot", command)
		}
	}
}

func TestWatchdogClientAsksTheWatchdog(t *testing.T) {
	var seen string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Error("missing report token")
		}
		seen = r.URL.String()
		_, _ = w.Write([]byte("Всё работает\n"))
	}))
	defer server.Close()

	client := newWatchdogClient(WatchdogConfig{Token: "fixture-token", ReportURL: server.URL + "/report", Timeout: 5 * time.Second})
	reply, err := client.report(context.Background(), "/mute", "2h")
	if err != nil {
		t.Fatal(err)
	}
	if reply != "Всё работает" {
		t.Fatalf("reply = %q", reply)
	}
	if !strings.Contains(seen, "cmd=%2Fmute") || !strings.Contains(seen, "arg=2h") {
		t.Fatalf("the command and its argument must reach the watchdog: %q", seen)
	}
}

func TestWatchdogClientReportsAnError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte("unknown command"))
	}))
	defer server.Close()

	client := newWatchdogClient(WatchdogConfig{ReportURL: server.URL + "/report"})
	if _, err := client.report(context.Background(), "/nope", ""); err == nil {
		t.Fatal("a 404 must be reported, not swallowed")
	}
}

func TestWatchdogClientWithoutAURL(t *testing.T) {
	client := newWatchdogClient(WatchdogConfig{})
	if client.configured() {
		t.Fatal("an empty URL must count as not configured")
	}
	if _, err := client.report(context.Background(), "/server", ""); err == nil {
		t.Fatal("want an error instead of a silent success")
	}
}

// telegramStub captures what the bot sends to Telegram.
type telegramStub struct {
	server *httptest.Server
	texts  []string
}

func newTelegramStub(t *testing.T) *telegramStub {
	t.Helper()
	stub := &telegramStub{}
	stub.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload struct {
			Text string `json:"text"`
		}
		_ = json.Unmarshal(body, &payload)
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			stub.texts = append(stub.texts, payload.Text)
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":{}}`))
	}))
	t.Cleanup(stub.server.Close)
	return stub
}

func botWithStub(t *testing.T, stub *telegramStub, watchdogURL string) *Bot {
	t.Helper()
	return &Bot{
		api:      &telegramAPI{token: "t", client: stub.server.Client(), baseURL: stub.server.URL},
		adminIDs: map[int64]struct{}{7: {}},
		watchdog: newWatchdogClient(WatchdogConfig{ReportURL: watchdogURL, Timeout: 5 * time.Second}),
		states:   map[int64]adminState{},
	}
}

func TestHandleWatchdogCommandRelaysTheAnswer(t *testing.T) {
	watchdog := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("Всё работает\nAPI: 200"))
	}))
	defer watchdog.Close()

	stub := newTelegramStub(t)
	bot := botWithStub(t, stub, watchdog.URL+"/report")

	if err := bot.handleWatchdogCommand(context.Background(), 7, "server", nil); err != nil {
		t.Fatal(err)
	}
	if len(stub.texts) != 1 || !strings.Contains(stub.texts[0], "API: 200") {
		t.Fatalf("the watchdog's answer must reach the chat, got %v", stub.texts)
	}
}

func TestHandleWatchdogCommandExplainsAFailure(t *testing.T) {
	watchdog := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer watchdog.Close()

	stub := newTelegramStub(t)
	bot := botWithStub(t, stub, watchdog.URL+"/report")

	if err := bot.handleWatchdogCommand(context.Background(), 7, "server", nil); err != nil {
		t.Fatal(err)
	}
	if len(stub.texts) != 1 || !strings.Contains(stub.texts[0], "Не смог спросить сторожа") {
		t.Fatalf("a failure must be explained in the chat, got %v", stub.texts)
	}
}

func TestHandleWatchdogCommandWithoutAWatchdog(t *testing.T) {
	stub := newTelegramStub(t)
	bot := botWithStub(t, stub, "")

	if err := bot.handleWatchdogCommand(context.Background(), 7, "stats", nil); err != nil {
		t.Fatal(err)
	}
	if len(stub.texts) != 1 || !strings.Contains(stub.texts[0], "WATCHDOG_REPORT_URL") {
		t.Fatalf("want an explanation naming the setting, got %v", stub.texts)
	}
}

func TestSendLongMessageSplitsOnLines(t *testing.T) {
	stub := newTelegramStub(t)
	bot := botWithStub(t, stub, "")

	long := strings.TrimRight(strings.Repeat("строка отчёта\n", 600), "\n")
	if err := bot.sendLongMessage(context.Background(), 7, long); err != nil {
		t.Fatal(err)
	}
	if len(stub.texts) < 2 {
		t.Fatalf("a report over the limit must be split, got %d message(s)", len(stub.texts))
	}
	for _, text := range stub.texts {
		if len([]rune(text)) > 3900 {
			t.Fatalf("a chunk is over Telegram's limit: %d runes", len([]rune(text)))
		}
	}
	if strings.Join(stub.texts, "\n") != long {
		t.Fatal("splitting changed the report")
	}
}

func TestSendLongMessageKeepsShortTextInOneMessage(t *testing.T) {
	stub := newTelegramStub(t)
	bot := botWithStub(t, stub, "")

	if err := bot.sendLongMessage(context.Background(), 7, "коротко"); err != nil {
		t.Fatal(err)
	}
	if len(stub.texts) != 1 || stub.texts[0] != "коротко" {
		t.Fatalf("got %v", stub.texts)
	}
}
