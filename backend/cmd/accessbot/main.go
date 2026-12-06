// Command accessbot is the Telegram bot the administrators use: it grants and
// revokes access to STROY by phone number, shows a client's analytics, and
// answers the questions about the server.
//
// It is the only process that reads this bot's messages. Telegram serves a
// token's updates to a single reader, so everything that answers in the chat
// has to be answered here — which is why the questions about the stack are
// forwarded to the watchdog and relayed back rather than answered by a second
// bot.
//
// It deliberately does not call config.Load: that validates the API's whole
// environment, and this process has no business holding the JWT secret or the
// S3 credentials. It reads the handful of values it actually uses.
package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/NursultanKoshoev11/OnlineProrab/backend/internal/accessbot"
	"github.com/NursultanKoshoev11/OnlineProrab/backend/internal/bootstrap"
	"github.com/NursultanKoshoev11/OnlineProrab/backend/internal/config"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))

	databaseURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if databaseURL == "" {
		slog.Error("DATABASE_URL is required")
		os.Exit(1)
	}

	rootCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	db := bootstrap.OpenDatabase(rootCtx, config.Config{DatabaseURL: databaseURL})
	defer db.Close()

	// Migrations are the API's job: it owns the schema and applies them on
	// every release. Two processes racing for the same ledger during a
	// deployment is a worse problem than a bot that waits for the schema.

	bot, err := accessbot.New(db, accessbot.Config{
		Token:           os.Getenv("SUPPORT_TELEGRAM_BOT_TOKEN"),
		AdminIDs:        os.Getenv("TELEGRAM_ACCESS_BOT_ADMIN_IDS"),
		PollTimeoutSecs: pollTimeoutSeconds(),
		Watchdog: accessbot.WatchdogConfig{
			ReportURL: strings.TrimSpace(os.Getenv("WATCHDOG_REPORT_URL")),
			// A /server report probes the whole stack, including two public
			// URLs, so the wait has to outlast something that is timing out.
			Timeout: 45 * time.Second,
		},
	})
	if err != nil {
		slog.Error("invalid access bot configuration", slog.String("error", err.Error()))
		os.Exit(1)
	}

	slog.Info("STROY access bot started")
	if err := bot.Run(rootCtx); err != nil {
		slog.Error("STROY access bot stopped with an error", slog.String("error", err.Error()))
		os.Exit(1)
	}
	slog.Info("STROY access bot stopped")
}

// pollTimeoutSeconds bounds Telegram's long poll. Out-of-range values fall
// back to the default instead of stopping the bot: an unreadable number is a
// reason to keep answering, not to go silent.
func pollTimeoutSeconds() int {
	const fallback = 25
	raw := strings.TrimSpace(os.Getenv("TELEGRAM_ACCESS_BOT_POLL_TIMEOUT_SECONDS"))
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil || value < 1 || value > 50 {
		slog.Warn("ignoring TELEGRAM_ACCESS_BOT_POLL_TIMEOUT_SECONDS",
			slog.String("value", raw), slog.Int("using", fallback))
		return fallback
	}
	return value
}
