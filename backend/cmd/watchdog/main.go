// Command watchdog watches the production stack and talks to Telegram.
//
// It runs beside the API in the same image. Two loops share the process: one
// probes the stack on a timer and reports what changed, the other answers
// commands typed in the chat. Both stop together when the container is asked
// to shut down.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/NursultanKoshoev11/OnlineProrab/backend/internal/watchdog"
)

func main() {
	if err := run(); err != nil {
		slog.Error("watchdog stopped", slog.String("error", err.Error()))
		os.Exit(1)
	}
}

func run() error {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	alertToken := strings.TrimSpace(os.Getenv("ALERT_TELEGRAM_BOT_TOKEN"))
	supportToken := strings.TrimSpace(os.Getenv("SUPPORT_TELEGRAM_BOT_TOKEN"))

	telegram := &watchdog.Telegram{
		Token:  firstNonEmpty(alertToken, supportToken),
		ChatID: firstNonEmpty(os.Getenv("ALERT_TELEGRAM_CHAT_ID"), os.Getenv("SUPPORT_TELEGRAM_CHAT_ID")),
	}
	if !telegram.Configured() {
		return errors.New("neither ALERT_TELEGRAM_* nor SUPPORT_TELEGRAM_* is set, so the watchdog would have nowhere to report")
	}

	// Sending is safe to share with another bot; long-polling is not. Telegram
	// hands a token's updates to one reader, so a second one steals them — and
	// the support token is already read by the access bot. Commands therefore
	// require a bot of the watchdog's own, while alerts work either way.
	commandsEnabled := alertToken != "" && alertToken != supportToken
	if !commandsEnabled {
		slog.Warn("watchdog answers no commands: it is using the support bot token, which another bot already polls. Create a bot for the watchdog and set ALERT_TELEGRAM_BOT_TOKEN and ALERT_TELEGRAM_CHAT_ID.")
	}

	pool, err := openPool(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		// A watchdog that refuses to start because one of the things it
		// watches is down is useless exactly when it is needed. Carry on and
		// let the database check report the failure.
		slog.Warn("watchdog starts without a database connection", slog.String("error", err.Error()))
	}
	if pool != nil {
		defer pool.Close()
	}

	snapshot := strings.TrimSpace(os.Getenv("WATCHDOG_CONTAINER_SNAPSHOT"))
	if os.Getenv("APP_ENV") == "production" && snapshot == "" {
		return errors.New("WATCHDOG_CONTAINER_SNAPSHOT required in production")
	}
	docker := &watchdog.DockerProbe{
		SnapshotPath: snapshot,
		SocketPath:   envOr("WATCHDOG_DOCKER_SOCKET", "/var/run/docker.sock"),
		Expect:       splitList(envOr("WATCHDOG_CONTAINERS", "stroy-api,stroy-postgres,stroy-caddy,stroy-website,stroy-obank-billing,stroy-access-bot")),
	}

	probes := []watchdog.Prober{
		watchdog.HTTPProbe{
			CheckName: "API (внутри)",
			URL:       envOr("WATCHDOG_API_HEALTH_URL", "http://api:8080/health"),
		},
		watchdog.HTTPProbe{
			CheckName: "API готовность",
			URL:       envOr("WATCHDOG_API_READY_URL", "http://api:8080/ready"),
		},
		watchdog.HTTPProbe{
			CheckName: "API (снаружи)",
			URL:       envOr("WATCHDOG_PUBLIC_API_URL", "https://api.stroy.com.kg/health"),
			Timeout:   15 * time.Second,
		},
		watchdog.HTTPProbe{
			CheckName: "Сайт",
			URL:       envOr("WATCHDOG_WEBSITE_URL", "https://stroy.com.kg/"),
			Timeout:   15 * time.Second,
		},
		watchdog.DiskProbe{
			Path:           envOr("WATCHDOG_DISK_PATH", "/host-root"),
			MaxUsedPercent: envFloat("WATCHDOG_DISK_MAX_PERCENT", 85),
		},
		watchdog.MemoryProbe{
			MinAvailablePercent: envFloat("WATCHDOG_MEMORY_MIN_PERCENT", 10),
		},
		docker,
	}
	if pool != nil {
		probes = append(probes, watchdog.DatabaseProbe{DB: pool, SlowAfter: envDuration("WATCHDOG_DB_SLOW_AFTER", 2*time.Second)})
	}
	if marker := os.Getenv("WATCHDOG_BACKUP_MARKER"); marker != "" {
		probes = append(probes, watchdog.BackupProbe{
			MarkerPath: marker,
			MaxAge:     envDuration("WATCHDOG_BACKUP_MAX_AGE", 8*time.Hour),
		})
	}

	monitor := &watchdog.Monitor{
		Probes:              probes,
		Notify:              telegram,
		FailuresBeforeAlert: int(envFloat("WATCHDOG_FAILURES_BEFORE_ALERT", 2)),
		Repeat:              envDuration("WATCHDOG_REPEAT", 6*time.Hour),
	}

	var queryer watchdog.Queryer
	if pool != nil {
		queryer = pool
	}
	bot := &watchdog.Bot{
		Telegram:      telegram,
		Monitor:       monitor,
		DB:            queryer,
		Docker:        docker,
		AllowedChatID: telegram.ChatID,
	}

	interval := envDuration("WATCHDOG_INTERVAL", time.Minute)
	slog.Info("watchdog started",
		slog.Int("probes", len(probes)),
		slog.String("interval", interval.String()),
	)

	announceStart(ctx, telegram, len(probes), interval, commandsEnabled)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		monitor.Run(ctx, interval)
	}()
	if commandsEnabled {
		wg.Add(1)
		go func() {
			defer wg.Done()
			bot.Run(ctx)
		}()
	}
	// The access bot owns the chat's updates, so it asks the watchdog over
	// the Docker network instead. The port is never published.
	reports := &watchdog.ReportServer{Bot: bot, Addr: envOr("WATCHDOG_REPORT_ADDR", ":8081"), Token: strings.TrimSpace(os.Getenv("WATCHDOG_REPORT_TOKEN"))}
	wg.Add(1)
	go func() {
		defer wg.Done()
		reports.Run(ctx)
	}()
	go func() {
		defer wg.Done()
		runDigest(ctx, telegram, queryer)
	}()
	wg.Wait()

	slog.Info("watchdog stopped cleanly")
	return nil
}

// announceStart tells the chat the watchdog is alive. Without it, silence is
// ambiguous: a healthy stack and a dead watchdog look exactly the same.
func announceStart(ctx context.Context, telegram *watchdog.Telegram, probeCount int, interval time.Duration, commands bool) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	text := fmt.Sprintf("🤖 Сторож запущен.\nПроверок: %d, раз в %s.\n/help — что умею.",
		probeCount, interval)
	if !commands {
		text = fmt.Sprintf("🤖 Сторож запущен.\nПроверок: %d, раз в %s.\n\nКоманды пока не работают: бот делит токен с ботом доступа, а читать сообщения может только один. Нужен отдельный бот — тогда появятся /status и /stats.",
			probeCount, interval)
	}
	if err := telegram.Send(ctx, text); err != nil {
		slog.Warn("watchdog could not announce its start", slog.String("error", err.Error()))
	}
}

// runDigest pushes the business summary once a day, so the numbers arrive
// without anybody remembering to ask.
func runDigest(ctx context.Context, telegram *watchdog.Telegram, db watchdog.Queryer) {
	hour := int(envFloat("WATCHDOG_DIGEST_HOUR", 9))
	if hour < 0 || hour > 23 {
		slog.Warn("watchdog daily summary disabled: hour out of range", slog.Int("hour", hour))
		return
	}

	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()

	var lastSent string
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			day := now.Format("2006-01-02")
			if now.Hour() != hour || now.Minute() != 0 || lastSent == day {
				continue
			}
			lastSent = day
			stats := watchdog.CollectStats(ctx, db)
			if err := telegram.Send(ctx, stats.Format(now)); err != nil {
				slog.Warn("watchdog could not send the daily summary", slog.String("error", err.Error()))
			}
		}
	}
}

// openPool keeps the watchdog's footprint on Postgres deliberately tiny: it
// shares the database with the API, which needs every connection it can get
// under load.
func openPool(ctx context.Context, url string) (*pgxpool.Pool, error) {
	if strings.TrimSpace(url) == "" {
		return nil, errors.New("DATABASE_URL is empty")
	}
	config, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("parse database configuration: %w", err)
	}
	config.MaxConns = 2
	config.MinConns = 0
	config.MaxConnIdleTime = time.Minute
	config.MaxConnLifetime = 30 * time.Minute

	connectCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	pool, err := pgxpool.NewWithConfig(connectCtx, config)
	if err != nil {
		return nil, fmt.Errorf("create database pool: %w", err)
	}
	if err := pool.Ping(connectCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	return pool, nil
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envFloat(key string, fallback float64) float64 {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		slog.Warn("watchdog ignores an unreadable setting",
			slog.String("key", key), slog.String("value", raw))
		return fallback
	}
	return v
}

func envDuration(key string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	v, err := time.ParseDuration(raw)
	if err != nil || v <= 0 {
		slog.Warn("watchdog ignores an unreadable duration",
			slog.String("key", key), slog.String("value", raw))
		return fallback
	}
	return v
}

func splitList(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
