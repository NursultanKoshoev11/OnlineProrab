package watchdog

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSplitMessageKeepsLinesWhole(t *testing.T) {
	text := "первая строка\nвторая строка\nтретья строка"
	chunks := splitMessage(text, 20)
	if len(chunks) < 2 {
		t.Fatalf("want the text split, got %d chunk(s)", len(chunks))
	}
	for _, chunk := range chunks {
		if len([]rune(chunk)) > 20 {
			t.Fatalf("chunk over the limit: %q", chunk)
		}
	}
	if strings.Join(chunks, "\n") != text {
		t.Fatalf("splitting lost or reordered text: %q", strings.Join(chunks, "\n"))
	}
}

func TestSplitMessageCutsOneOverlongLine(t *testing.T) {
	line := strings.Repeat("я", 50)
	chunks := splitMessage(line, 20)
	if len(chunks) != 3 {
		t.Fatalf("want three chunks, got %d: %v", len(chunks), chunks)
	}
	for _, chunk := range chunks {
		if len([]rune(chunk)) > 20 {
			t.Fatalf("chunk over the limit: %d runes", len([]rune(chunk)))
		}
	}
	if strings.Join(chunks, "") != line {
		t.Fatal("cutting a long line lost characters")
	}
}

func TestSplitMessageLeavesShortTextAlone(t *testing.T) {
	if chunks := splitMessage("коротко", 100); len(chunks) != 1 || chunks[0] != "коротко" {
		t.Fatalf("short text must pass through, got %v", chunks)
	}
}

func TestTelegramSendPostsToTheChat(t *testing.T) {
	type payload struct {
		ChatID    string `json:"chat_id"`
		Text      string `json:"text"`
		ParseMode string `json:"parse_mode"`
	}
	var got []payload

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/sendMessage") {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		body, _ := io.ReadAll(r.Body)
		var p payload
		if err := json.Unmarshal(body, &p); err != nil {
			t.Errorf("bad body: %v", err)
		}
		got = append(got, p)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	tg := &Telegram{Token: "test-token", ChatID: "-100500", BaseURL: server.URL, HTTP: server.Client()}
	if err := tg.Send(context.Background(), "привет"); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("want one request, got %d", len(got))
	}
	if got[0].ChatID != "-100500" || got[0].Text != "привет" || got[0].ParseMode != "HTML" {
		t.Fatalf("unexpected payload: %+v", got[0])
	}
}

func TestTelegramSendSplitsLongReports(t *testing.T) {
	var requests int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests++
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	tg := &Telegram{Token: "t", ChatID: "1", BaseURL: server.URL, HTTP: server.Client()}
	long := strings.TrimRight(strings.Repeat("строка отчёта\n", 600), "\n")
	if err := tg.Send(context.Background(), long); err != nil {
		t.Fatal(err)
	}
	if requests < 2 {
		t.Fatalf("a report over the limit must be sent in parts, got %d request(s)", requests)
	}
}

func TestTelegramSendReportsAnApiError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"ok":false,"description":"chat not found"}`))
	}))
	defer server.Close()

	tg := &Telegram{Token: "t", ChatID: "1", BaseURL: server.URL, HTTP: server.Client()}
	err := tg.Send(context.Background(), "привет")
	if err == nil || !strings.Contains(err.Error(), "chat not found") {
		t.Fatalf("want the API complaint passed through, got %v", err)
	}
}

func TestTelegramSendRefusesWithoutConfiguration(t *testing.T) {
	if err := (&Telegram{}).Send(context.Background(), "x"); err == nil {
		t.Fatal("an unconfigured client must not pretend it sent anything")
	}
}

func TestTelegramUpdatesAdvancesTheOffset(t *testing.T) {
	var seenQuery string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenQuery = r.URL.RawQuery
		_, _ = w.Write([]byte(`{"ok":true,"result":[
			{"update_id":41,"message":{"chat":{"id":7},"text":"/status"}},
			{"update_id":42,"message":{"chat":{"id":7},"text":"/stats"}}
		]}`))
	}))
	defer server.Close()

	tg := &Telegram{Token: "t", ChatID: "7", BaseURL: server.URL, HTTP: server.Client()}
	updates, next, err := tg.Updates(context.Background(), 40, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(updates) != 2 || updates[1].Text() != "/stats" || updates[0].ChatID() != 7 {
		t.Fatalf("unexpected updates: %+v", updates)
	}
	if next != 43 {
		t.Fatalf("next offset = %d, want 43", next)
	}
	if !strings.Contains(seenQuery, "offset=40") {
		t.Fatalf("the offset must be passed on: %q", seenQuery)
	}
}

func TestUpdateIgnoresMessagesWithoutAChat(t *testing.T) {
	var u Update
	if u.ChatID() != 0 || u.Text() != "" {
		t.Fatalf("an empty update must read as empty, got chat=%d text=%q", u.ChatID(), u.Text())
	}
}
