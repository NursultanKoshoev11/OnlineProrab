package watchdog

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"
)

// Bot answers questions in the chat. Alerts tell you when something broke;
// this is for the other direction — opening the chat on the bus and asking
// how the thing is doing.
type Bot struct {
	Telegram *Telegram
	Monitor  *Monitor
	DB       Queryer
	Docker   *DockerProbe
	// AllowedChatID is the only chat the bot takes orders from. Anything
	// else is ignored in silence: a bot that argues with strangers invites
	// them to keep trying.
	AllowedChatID string
	Now           func() time.Time
	// RetryAfter is how long to wait after a failed poll. Zero means ten
	// seconds; tests set it small.
	RetryAfter time.Duration
}

func (b *Bot) retryAfter() time.Duration {
	if b.RetryAfter > 0 {
		return b.RetryAfter
	}
	return 10 * time.Second
}

// conflictsBeforeGivingUp spans about half a minute of retries, longer than
// two watchdog containers overlap during a deployment and short enough that a
// token shared by mistake is not fought over.
const conflictsBeforeGivingUp = 3

// isConflict reports whether Telegram refused because somebody else holds the
// long poll for this bot.
func isConflict(err error) bool {
	return err != nil && strings.Contains(err.Error(), "409")
}

func (b *Bot) now() time.Time {
	if b.Now != nil {
		return b.Now()
	}
	return time.Now()
}

// Run polls Telegram for commands until the context is cancelled.
func (b *Bot) Run(ctx context.Context) {
	if b.Telegram == nil || !b.Telegram.Configured() {
		slog.Warn("watchdog bot disabled: telegram is not configured")
		return
	}

	var offset int64
	conflicts := 0
	for {
		if ctx.Err() != nil {
			return
		}
		updates, next, err := b.Telegram.Updates(ctx, offset, 50)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			// A 409 means another process is already long-polling this
			// token. Two pollers steal each other's updates, so retrying
			// does not just fail — it breaks the other bot. A few in a row
			// are tolerated, because during a redeploy the previous
			// container can still be winding down.
			if isConflict(err) {
				conflicts++
				if conflicts >= conflictsBeforeGivingUp {
					slog.Error("watchdog stops reading commands: another bot is already polling this token; give the watchdog its own bot via ALERT_TELEGRAM_BOT_TOKEN",
						slog.String("error", err.Error()))
					return
				}
			} else {
				conflicts = 0
			}
			slog.Warn("watchdog could not read telegram updates", slog.String("error", err.Error()))
			select {
			case <-ctx.Done():
				return
			case <-time.After(b.retryAfter()):
			}
			continue
		}
		conflicts = 0
		offset = next

		for _, update := range updates {
			reply, ok := b.Handle(ctx, update)
			if !ok {
				continue
			}
			if err := b.Telegram.Send(ctx, reply); err != nil {
				slog.Warn("watchdog could not answer in telegram", slog.String("error", err.Error()))
			}
		}
	}
}

// Handle turns one update into a reply. The second result is false when the
// bot should stay quiet — a message from another chat, or no command at all.
func (b *Bot) Handle(ctx context.Context, update Update) (string, bool) {
	chatID := update.ChatID()
	if chatID == 0 {
		return "", false
	}
	if b.AllowedChatID != "" && strconv.FormatInt(chatID, 10) != strings.TrimSpace(b.AllowedChatID) {
		return "", false
	}

	text := update.Text()
	if !strings.HasPrefix(text, "/") {
		return "", false
	}

	command, argument, _ := strings.Cut(text, " ")
	command = strings.ToLower(strings.TrimSpace(command))
	// Telegram appends @botname when several bots share a group.
	if at := strings.Index(command, "@"); at > 0 {
		command = command[:at]
	}
	argument = strings.TrimSpace(argument)

	if reply, known := b.Report(ctx, command, argument); known {
		return reply, true
	}
	return "Не знаю такой команды. /help покажет список.", true
}

// Report answers one command. The second result is false when the command is
// not the watchdog's, which is how the access bot asks whether a command it
// does not recognise belongs here.
func (b *Bot) Report(ctx context.Context, command, argument string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(command)) {
	case "/start", "/help":
		return helpText(), true
	// /status reads as "the user's status" in the access bot, so the stack
	// goes by /server there. Both names work, to keep one vocabulary.
	case "/server", "/status":
		return b.statusReport(ctx), true
	case "/stats":
		return CollectStats(ctx, b.DB).Format(b.now()), true
	case "/containers":
		return b.containersReport(ctx), true
	case "/mute":
		return b.mute(argument), true
	case "/unmute":
		b.Monitor.Mute(time.Time{})
		return "🔔 Оповещения снова включены.", true
	default:
		return "", false
	}
}

func helpText() string {
	return strings.Join([]string{
		"🤖 <b>Сторож STROY</b>",
		"",
		"Сам пишет сюда, когда что-то ломается, и когда снова чинится.",
		"",
		"<b>Команды</b>",
		"/status — что сейчас со стендом",
		"/stats — люди, объекты, расходы, подписки",
		"/containers — состояние контейнеров",
		"/mute 2h — помолчать 2 часа (можно 30m, 1h, 1d)",
		"/unmute — снова оповещать",
		"/help — это сообщение",
	}, "\n")
}

func (b *Bot) statusReport(ctx context.Context) string {
	if b.Monitor == nil {
		return "Мониторинг не настроен."
	}
	results := b.Monitor.RunOnce(ctx)

	var good, bad []Status
	for _, res := range results {
		if res.OK {
			good = append(good, res)
			continue
		}
		bad = append(bad, res)
	}

	var sb strings.Builder
	if len(bad) == 0 {
		sb.WriteString("🟢 <b>Всё работает</b>\n")
	} else {
		fmt.Fprintf(&sb, "🔴 <b>Проблем: %d</b>\n", len(bad))
	}
	sb.WriteString(b.now().Format("02.01.2006 15:04 MST"))
	sb.WriteString("\n")

	if muted := b.Monitor.MutedUntil(); !muted.IsZero() {
		fmt.Fprintf(&sb, "🔕 Оповещения выключены до %s\n", muted.Format("15:04"))
	}

	for _, res := range bad {
		fmt.Fprintf(&sb, "\n❌ <b>%s</b>\n%s\n", res.Name, res.Detail)
	}
	for _, res := range good {
		fmt.Fprintf(&sb, "\n✅ <b>%s</b>\n%s\n", res.Name, res.Detail)
	}
	return strings.TrimRight(sb.String(), "\n")
}

func (b *Bot) containersReport(ctx context.Context) string {
	if b.Docker == nil {
		return "Доступ к Docker не настроен."
	}
	containers, err := b.Docker.List(ctx)
	if err != nil {
		return fmt.Sprintf("Не удалось опросить Docker: %v", err)
	}
	if len(containers) == 0 {
		return "Docker не вернул ни одного контейнера."
	}

	var sb strings.Builder
	sb.WriteString("🐳 <b>Контейнеры</b>\n")
	for _, c := range containers {
		mark := "✅"
		if c.State != "running" || strings.Contains(c.Status, "(unhealthy)") {
			mark = "❌"
		}
		fmt.Fprintf(&sb, "\n%s <b>%s</b>\n%s", mark, c.Name, c.Status)
	}
	return sb.String()
}

func (b *Bot) mute(argument string) string {
	if b.Monitor == nil {
		return "Мониторинг не настроен."
	}
	d, err := parseMuteDuration(argument)
	if err != nil {
		return "Не понял, на сколько молчать. Например: /mute 30m, /mute 2h, /mute 1d"
	}
	until := b.now().Add(d)
	b.Monitor.Mute(until)
	return fmt.Sprintf("🔕 Молчу %s, до %s. Вернуть раньше — /unmute.",
		humanDuration(d), until.Format("15:04"))
}

// parseMuteDuration accepts what a person types in a hurry: 30m, 2h, 1d, or
// a bare number meaning minutes.
func parseMuteDuration(text string) (time.Duration, error) {
	text = strings.ToLower(strings.TrimSpace(text))
	if text == "" {
		return time.Hour, nil
	}
	if strings.HasSuffix(text, "d") {
		days, err := strconv.Atoi(strings.TrimSuffix(text, "d"))
		if err != nil || days <= 0 {
			return 0, fmt.Errorf("invalid days: %q", text)
		}
		return time.Duration(days) * 24 * time.Hour, nil
	}
	if minutes, err := strconv.Atoi(text); err == nil {
		if minutes <= 0 {
			return 0, fmt.Errorf("invalid minutes: %q", text)
		}
		return time.Duration(minutes) * time.Minute, nil
	}
	d, err := time.ParseDuration(text)
	if err != nil {
		return 0, err
	}
	if d <= 0 {
		return 0, fmt.Errorf("invalid duration: %q", text)
	}
	return d, nil
}
