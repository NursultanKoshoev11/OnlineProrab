package watchdog

import (
	"context"
	"crypto/subtle"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"
)

// ReportServer answers the access bot's questions about the stack.
//
// Telegram serves a bot token's updates to one reader, and that reader is the
// access bot. So the watchdog does not read the chat: the access bot forwards
// the commands it does not own to this endpoint and relays the answer. That
// keeps one bot for everything while the monitoring stays here, next to the
// host metrics and the probes.
type ReportServer struct {
	Token string
	Bot   *Bot
	// Addr defaults to :8081. It is never published outside the Docker
	// network: the only caller is the access bot container.
	Addr string
}

// Run serves until the context is cancelled.
func (s *ReportServer) Run(ctx context.Context) {
	addr := s.Addr
	if addr == "" {
		addr = ":8081"
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/report", s.handleReport)
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok\n"))
	})

	server := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
		// A /server report probes everything, including two public URLs, so
		// the write timeout has to outlast a stack that is timing out.
		WriteTimeout: 60 * time.Second,
	}

	listener, err := net.Listen("tcp", addr)
	if err != nil {
		slog.Error("watchdog could not open the report port, so the bot's commands will not work",
			slog.String("addr", addr), slog.String("error", err.Error()))
		return
	}

	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdownCtx)
	}()

	slog.Info("watchdog report endpoint listening", slog.String("addr", addr))
	if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
		slog.Error("watchdog report endpoint stopped", slog.String("error", err.Error()))
	}
}

func (s *ReportServer) handleReport(w http.ResponseWriter, r *http.Request) {
	if s.Token == "" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+s.Token)) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Method != http.MethodGet {
		w.Header().Set("Allow", http.MethodGet)
		http.Error(w, "only GET", http.StatusMethodNotAllowed)
		return
	}
	if s.Bot == nil {
		http.Error(w, "watchdog is not wired up", http.StatusServiceUnavailable)
		return
	}

	command := strings.TrimSpace(r.URL.Query().Get("cmd"))
	if command == "" {
		http.Error(w, "cmd is required", http.StatusBadRequest)
		return
	}
	if !strings.HasPrefix(command, "/") {
		command = "/" + command
	}

	// The access bot sends plain text, so tell the report to leave the HTML
	// out rather than showing the tags to the reader.
	plain := r.URL.Query().Get("format") != "html"

	ctx, cancel := context.WithTimeout(r.Context(), 50*time.Second)
	defer cancel()

	reply, known := s.Bot.Report(ctx, command, strings.TrimSpace(r.URL.Query().Get("arg")))
	if !known {
		http.Error(w, fmt.Sprintf("unknown command %q", command), http.StatusNotFound)
		return
	}
	if plain {
		reply = stripHTML(reply)
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte(reply))
}

// stripHTML removes the few tags the reports use. A full HTML parser would be
// dishonest about the input: these strings are built here, and <b> is all
// they contain.
func stripHTML(text string) string {
	for _, tag := range []string{"<b>", "</b>", "<i>", "</i>", "<code>", "</code>"} {
		text = strings.ReplaceAll(text, tag, "")
	}
	return text
}
