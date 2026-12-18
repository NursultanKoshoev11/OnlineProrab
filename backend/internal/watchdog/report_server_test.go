package watchdog

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func reportServerFixture(t *testing.T) *ReportServer {
	t.Helper()
	probe := ProbeFunc{ProbeName: "API", Fn: func(context.Context) Status {
		return Status{Name: "API", OK: true, Detail: "200"}
	}}
	bot, _ := botFixture(t, probe)
	return &ReportServer{Bot: bot, Token: "fixture-token"}
}

func signedReport(method, path string) *http.Request {
	req := httptest.NewRequest(method, path, nil)
	req.Header.Set("Authorization", "Bearer fixture-token")
	return req
}

func TestReportsRequirePrivateToken(t *testing.T) {
	server := reportServerFixture(t)
	for _, auth := range []string{"", "Bearer other"} {
		req := httptest.NewRequest(http.MethodGet, "/report?cmd=mute&arg=30m", nil)
		req.Header.Set("Authorization", auth)
		recorder := httptest.NewRecorder()
		server.handleReport(recorder, req)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("unauthorized report status %d", recorder.Code)
		}
	}
}

func TestReportEndpointAnswersInPlainText(t *testing.T) {
	server := reportServerFixture(t)
	recorder := httptest.NewRecorder()
	server.handleReport(recorder, signedReport(http.MethodGet, "/report?cmd=server"))

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %q", recorder.Code, recorder.Body.String())
	}
	body := recorder.Body.String()
	if !strings.Contains(body, "Всё работает") {
		t.Fatalf("body = %q", body)
	}
	// The access bot sends plain text, so tags would be shown to the reader.
	if strings.Contains(body, "<b>") {
		t.Fatalf("HTML must be stripped: %q", body)
	}
}

func TestReportEndpointKeepsHTMLWhenAsked(t *testing.T) {
	server := reportServerFixture(t)
	recorder := httptest.NewRecorder()
	server.handleReport(recorder, signedReport(http.MethodGet, "/report?cmd=server&format=html"))

	if !strings.Contains(recorder.Body.String(), "<b>") {
		t.Fatalf("want HTML, got %q", recorder.Body.String())
	}
}

func TestReportEndpointAcceptsACommandWithoutASlash(t *testing.T) {
	server := reportServerFixture(t)
	recorder := httptest.NewRecorder()
	server.handleReport(recorder, signedReport(http.MethodGet, "/report?cmd=mute&arg=30m"))

	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d", recorder.Code)
	}
	if !strings.Contains(recorder.Body.String(), "Молчу") {
		t.Fatalf("body = %q", recorder.Body.String())
	}
	if server.Bot.Monitor.MutedUntil().IsZero() {
		t.Fatal("the mute must actually take effect")
	}
}

func TestReportEndpointRefusesUnknownCommands(t *testing.T) {
	server := reportServerFixture(t)
	recorder := httptest.NewRecorder()
	server.handleReport(recorder, signedReport(http.MethodGet, "/report?cmd=deploy"))

	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", recorder.Code)
	}
}

func TestReportEndpointRequiresACommand(t *testing.T) {
	server := reportServerFixture(t)
	recorder := httptest.NewRecorder()
	server.handleReport(recorder, signedReport(http.MethodGet, "/report"))

	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", recorder.Code)
	}
}

func TestReportEndpointRefusesWrites(t *testing.T) {
	server := reportServerFixture(t)
	recorder := httptest.NewRecorder()
	server.handleReport(recorder, signedReport(http.MethodPost, "/report?cmd=server"))

	if recorder.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status = %d, want 405", recorder.Code)
	}
}

func TestBotReportRejectsCommandsThatAreNotItsOwn(t *testing.T) {
	bot, _ := botFixture(t)
	if _, known := bot.Report(context.Background(), "/grant", "+996700000001 3m"); known {
		t.Fatal("/grant belongs to the access bot")
	}
	if _, known := bot.Report(context.Background(), "/server", ""); !known {
		t.Fatal("/server is the watchdog's")
	}
}

func TestStripHTML(t *testing.T) {
	if got := stripHTML("<b>Сводка</b>\n<i>x</i>"); got != "Сводка\nx" {
		t.Fatalf("stripHTML = %q", got)
	}
}
