package accessbot

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// WatchdogConfig points the bot at the watchdog's report endpoint.
//
// Telegram serves a bot token's updates to a single reader, and that reader is
// this bot. So the commands about the stack are answered here too: the bot
// forwards them to the watchdog, which reads a host status snapshot and runs
// probes, and relays the answer. One bot, one chat, everything in it.
type WatchdogConfig struct {
	// ReportURL is the watchdog's endpoint, e.g.
	// http://stroy-watchdog:8081/report. Empty turns the commands off.
	ReportURL string
	Token     string
	Timeout   time.Duration
}

type watchdogClient struct {
	token   string
	url     string
	timeout time.Duration
	client  *http.Client
}

func newWatchdogClient(cfg WatchdogConfig) watchdogClient {
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 45 * time.Second
	}
	return watchdogClient{
		token:   cfg.Token,
		url:     strings.TrimSpace(cfg.ReportURL),
		timeout: timeout,
		client:  &http.Client{Timeout: timeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
}

func (c watchdogClient) configured() bool { return c.url != "" }

// report asks the watchdog one question and returns its answer as plain text.
func (c watchdogClient) report(ctx context.Context, command, argument string) (string, error) {
	if !c.configured() {
		return "", fmt.Errorf("watchdog report URL is not configured")
	}

	endpoint, err := url.Parse(c.url)
	if err != nil {
		return "", fmt.Errorf("parse watchdog report URL: %w", err)
	}
	query := endpoint.Query()
	query.Set("cmd", command)
	if argument != "" {
		query.Set("arg", argument)
	}
	endpoint.RawQuery = query.Encode()

	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return "", err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("watchdog answered %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	if readErr != nil {
		return "", readErr
	}
	return strings.TrimSpace(string(body)), nil
}

// watchdogCommands are the commands this bot forwards to the watchdog.
// /status is missing on purpose: here it means a client's access, and taking
// it for the server would be a trap for whoever types it in a hurry.
var watchdogCommands = map[string]struct{}{
	"server":     {},
	"stats":      {},
	"containers": {},
	"mute":       {},
	"unmute":     {},
}

func isWatchdogCommand(command string) bool {
	_, ok := watchdogCommands[command]
	return ok
}

// handleWatchdogCommand answers a question about the stack.
func (b *Bot) handleWatchdogCommand(ctx context.Context, chatID int64, command string, args []string) error {
	if !b.watchdog.configured() {
		return b.api.sendMessage(ctx, chatID,
			"Сторож не подключён, поэтому про сервер сказать нечего. Проверьте WATCHDOG_REPORT_URL у этого бота.")
	}

	reply, err := b.watchdog.report(ctx, "/"+command, strings.Join(args, " "))
	if err != nil {
		return b.api.sendMessage(ctx, chatID,
			"Не смог спросить сторожа: "+err.Error()+"\nСам сторож при этом мог продолжать писать алерты.")
	}
	if reply == "" {
		return b.api.sendMessage(ctx, chatID, "Сторож ответил пустым сообщением.")
	}
	return b.sendLongMessage(ctx, chatID, reply)
}

// sendLongMessage splits on line boundaries: Telegram refuses a message over
// 4096 characters, and a container list on a busy host gets close.
func (b *Bot) sendLongMessage(ctx context.Context, chatID int64, text string) error {
	const limit = 3900
	if len([]rune(text)) <= limit {
		return b.api.sendMessage(ctx, chatID, text)
	}

	var current []rune
	flush := func() error {
		if len(current) == 0 {
			return nil
		}
		chunk := string(current)
		current = nil
		return b.api.sendMessage(ctx, chatID, chunk)
	}

	for _, line := range strings.Split(text, "\n") {
		runes := []rune(line)
		for len(runes) > limit {
			if err := flush(); err != nil {
				return err
			}
			if err := b.api.sendMessage(ctx, chatID, string(runes[:limit])); err != nil {
				return err
			}
			runes = runes[limit:]
		}
		if len(current) > 0 && len(current)+len(runes)+1 > limit {
			if err := flush(); err != nil {
				return err
			}
		}
		if len(current) > 0 {
			current = append(current, '\n')
		}
		current = append(current, runes...)
	}
	return flush()
}
