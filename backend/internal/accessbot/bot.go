package accessbot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/NursultanKoshoev11/OnlineProrab/backend/internal/analytics"
	"github.com/NursultanKoshoev11/OnlineProrab/backend/internal/database"
	"github.com/NursultanKoshoev11/OnlineProrab/backend/internal/subscriptions"
)

const (
	defaultPollTimeout = 25 * time.Second
	telegramHTTPBuffer = 5 * time.Second
)

type Config struct {
	Token           string
	AdminIDs        string
	PollTimeoutSecs int
	// Watchdog is optional: without it the bot simply says it cannot see the
	// server, and everything about access keeps working.
	Watchdog WatchdogConfig
}

type Bot struct {
	db          *database.DB
	api         *telegramAPI
	adminIDs    map[int64]struct{}
	pollTimeout time.Duration
	watchdog    watchdogClient
	statesMu    sync.Mutex
	states      map[int64]adminState
}

type adminState struct {
	Action       string
	Stage        string
	Phone        string
	DurationDays int
	Plan         string
}

type update struct {
	UpdateID      int64          `json:"update_id"`
	Message       *message       `json:"message,omitempty"`
	CallbackQuery *callbackQuery `json:"callback_query,omitempty"`
}

type message struct {
	Text    string   `json:"text,omitempty"`
	From    *user    `json:"from,omitempty"`
	Chat    chat     `json:"chat"`
	Contact *contact `json:"contact,omitempty"`
}

type contact struct {
	PhoneNumber string `json:"phone_number"`
}

type callbackQuery struct {
	ID      string   `json:"id"`
	From    *user    `json:"from,omitempty"`
	Message *message `json:"message,omitempty"`
	Data    string   `json:"data,omitempty"`
}

type user struct {
	ID int64 `json:"id"`
}

type chat struct {
	ID   int64  `json:"id"`
	Type string `json:"type"`
}

type telegramAPI struct {
	token  string
	client *http.Client
	// baseURL defaults to the public Bot API; tests point it at a stub.
	baseURL string
}

func (b *telegramAPI) base() string {
	if strings.TrimSpace(b.baseURL) != "" {
		return strings.TrimSuffix(b.baseURL, "/")
	}
	return "https://api.telegram.org"
}

type apiEnvelope[T any] struct {
	OK          bool   `json:"ok"`
	Result      T      `json:"result"`
	Description string `json:"description,omitempty"`
}

type sendMessageRequest struct {
	ChatID      int64  `json:"chat_id"`
	Text        string `json:"text"`
	ReplyMarkup any    `json:"reply_markup,omitempty"`
}

type inlineKeyboardMarkup struct {
	InlineKeyboard [][]inlineKeyboardButton `json:"inline_keyboard"`
}

type inlineKeyboardButton struct {
	Text         string `json:"text"`
	CallbackData string `json:"callback_data,omitempty"`
}

type replyKeyboardMarkup struct {
	Keyboard        [][]keyboardButton `json:"keyboard"`
	ResizeKeyboard  bool               `json:"resize_keyboard,omitempty"`
	OneTimeKeyboard bool               `json:"one_time_keyboard,omitempty"`
}

type keyboardButton struct {
	Text           string `json:"text"`
	RequestContact bool   `json:"request_contact,omitempty"`
}

type removeKeyboardMarkup struct {
	RemoveKeyboard bool `json:"remove_keyboard"`
}

type botCommand struct {
	Command     string `json:"command"`
	Description string `json:"description"`
}

type botCommandScope struct {
	Type   string `json:"type"`
	ChatID int64  `json:"chat_id,omitempty"`
}

var adminBotCommands = []botCommand{
	{Command: "start", Description: "Открыть меню управления доступом"},
	{Command: "help", Description: "Показать инструкцию и примеры"},
	{Command: "grant", Description: "Выдать или продлить доступ"},
	{Command: "status", Description: "Проверить доступ по номеру"},
	{Command: "analytics", Description: "Показать аналитику клиента"},
	{Command: "revoke", Description: "Отозвать доступ по номеру"},
	{Command: "server", Description: "Состояние сервера и сервисов"},
	{Command: "stats", Description: "Сводка: люди, объекты, расходы"},
	{Command: "containers", Description: "Состояние контейнеров"},
	{Command: "mute", Description: "Помолчать с алертами: 30m, 2h, 1d"},
	{Command: "unmute", Description: "Снова присылать алерты"},
	{Command: "id", Description: "Показать свой Telegram ID"},
}

func New(db *database.DB, cfg Config) (*Bot, error) {
	if db == nil || db.Pool == nil {
		return nil, errors.New("database is not initialized")
	}
	if strings.TrimSpace(cfg.Token) == "" {
		return nil, errors.New("SUPPORT_TELEGRAM_BOT_TOKEN is required")
	}
	adminIDs, err := parseAdminIDs(cfg.AdminIDs)
	if err != nil {
		return nil, err
	}
	pollTimeout := defaultPollTimeout
	if cfg.PollTimeoutSecs > 0 {
		pollTimeout = time.Duration(cfg.PollTimeoutSecs) * time.Second
	}
	return &Bot{
		db:          db,
		api:         &telegramAPI{token: strings.TrimSpace(cfg.Token), client: &http.Client{Timeout: pollTimeout + telegramHTTPBuffer}},
		adminIDs:    adminIDs,
		pollTimeout: pollTimeout,
		watchdog:    newWatchdogClient(cfg.Watchdog),
		states:      make(map[int64]adminState),
	}, nil
}

func (b *Bot) Run(ctx context.Context) error {
	if err := b.configureCommands(ctx); err != nil {
		slog.ErrorContext(ctx, "access bot command menu setup failed", "error", err)
	}

	var offset int64
	for {
		if err := ctx.Err(); err != nil {
			return nil
		}

		updates, err := b.api.getUpdates(ctx, offset, int(b.pollTimeout.Seconds()))
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			slog.ErrorContext(ctx, "access bot polling failed", "error", err)
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(3 * time.Second):
			}
			continue
		}
		for _, item := range updates {
			if item.UpdateID >= offset {
				offset = item.UpdateID + 1
			}
			if err := b.handleUpdate(ctx, item); err != nil {
				slog.ErrorContext(ctx, "access bot update failed", "error", err)
			}
		}
	}
}

func (b *Bot) configureCommands(ctx context.Context) error {
	for adminID := range b.adminIDs {
		if err := b.api.setMyCommands(ctx, adminBotCommands, botCommandScope{
			Type:   "chat",
			ChatID: adminID,
		}); err != nil {
			return fmt.Errorf("configure commands for admin %d: %w", adminID, err)
		}
	}
	return nil
}

func (b *Bot) handleUpdate(ctx context.Context, item update) error {
	if item.CallbackQuery != nil {
		return b.handleCallback(ctx, item.CallbackQuery)
	}
	if item.Message == nil || item.Message.From == nil || item.Message.Chat.Type != "private" {
		return nil
	}
	if item.Message.Contact != nil {
		if _, ok := b.adminIDs[item.Message.From.ID]; !ok {
			return b.api.sendMessage(ctx, item.Message.Chat.ID, "Доступ к этому боту есть только у администратора.")
		}
		_, err := b.handleFlowInput(ctx, item.Message.Chat.ID, item.Message.From.ID, item.Message.Contact.PhoneNumber)
		return err
	}
	text := strings.TrimSpace(item.Message.Text)
	if text == "" {
		return nil
	}
	if !strings.HasPrefix(text, "/") {
		if _, ok := b.adminIDs[item.Message.From.ID]; !ok {
			return b.api.sendMessage(ctx, item.Message.Chat.ID, "Доступ к этому боту есть только у администратора.")
		}
		handled, err := b.handleFlowInput(ctx, item.Message.Chat.ID, item.Message.From.ID, text)
		if handled {
			return err
		}
		return b.sendMenu(ctx, item.Message.Chat.ID, "Выберите действие в панели управления:")
	}

	command, args := splitCommand(text)
	if command == "id" {
		return b.api.sendMessage(ctx, item.Message.Chat.ID, fmt.Sprintf("Ваш Telegram ID: %d", item.Message.From.ID))
	}
	if _, ok := b.adminIDs[item.Message.From.ID]; !ok {
		return b.api.sendMessage(ctx, item.Message.Chat.ID, "Доступ к этому боту есть только у администратора.")
	}

	switch command {
	case "start", "help":
		return b.sendMenu(ctx, item.Message.Chat.ID, helpText())
	case "grant":
		return b.handleGrant(ctx, item.Message.Chat.ID, item.Message.From.ID, args)
	case "status":
		return b.handleStatus(ctx, item.Message.Chat.ID, args)
	case "analytics":
		b.setState(item.Message.Chat.ID, adminState{Action: "analytics", Stage: "select_phone"})
		return b.sendUserPicker(ctx, item.Message.Chat.ID, "analytics")
	case "revoke":
		return b.handleRevoke(ctx, item.Message.Chat.ID, args)
	default:
		if isWatchdogCommand(command) {
			return b.handleWatchdogCommand(ctx, item.Message.Chat.ID, command, args)
		}
		return b.api.sendMessage(ctx, item.Message.Chat.ID, "Неизвестная команда. Нажмите /help.")
	}
}

func (b *Bot) handleCallback(ctx context.Context, query *callbackQuery) error {
	if query == nil || query.Message == nil || query.From == nil || query.Message.Chat.Type != "private" {
		return nil
	}
	if err := b.api.answerCallbackQuery(ctx, query.ID); err != nil {
		slog.ErrorContext(ctx, "access bot callback acknowledgement failed", "error", err)
	}
	chatID := query.Message.Chat.ID
	if _, ok := b.adminIDs[query.From.ID]; !ok {
		return b.api.sendMessage(ctx, chatID, "Доступ к этому боту есть только у администратора.")
	}

	parts := strings.SplitN(query.Data, ":", 3)
	if len(parts) == 0 {
		return nil
	}
	action := parts[0]
	value := ""
	if len(parts) > 1 {
		value = parts[1]
	}
	slog.InfoContext(ctx, "access bot callback received", "action", action)

	switch action {
	case "menu":
		b.clearState(chatID)
		if value == "help" {
			return b.sendMenu(ctx, chatID, helpText())
		}
		return b.sendMenu(ctx, chatID, "")
	case "cancel":
		b.clearState(chatID)
		return b.sendMenu(ctx, chatID, "")
	case "grant":
		return b.handleGrantCallback(ctx, chatID, query.From.ID, value, parts)
	case "status":
		return b.handleStatusCallback(ctx, chatID, value, parts)
	case "analytics":
		return b.handleAnalyticsCallback(ctx, chatID, value, parts)
	case "revoke":
		return b.handleRevokeCallback(ctx, chatID, value, parts)
	default:
		return b.sendMenu(ctx, chatID, "Выберите действие в панели управления:")
	}
}

func (b *Bot) handleAnalyticsCallback(ctx context.Context, chatID int64, value string, parts []string) error {
	switch value {
	case "start":
		b.setState(chatID, adminState{Action: "analytics", Stage: "select_phone"})
		return b.sendUserPicker(ctx, chatID, "analytics")
	case "manual":
		b.setState(chatID, adminState{Action: "analytics", Stage: "input_phone"})
		return b.askForPhone(ctx, chatID, "Введите номер телефона или нажмите «📱 Отправить контакт»:")
	case "phone":
		if len(parts) < 3 {
			return b.sendUserPicker(ctx, chatID, "analytics")
		}
		b.clearState(chatID)
		if err := b.api.sendMessage(ctx, chatID, "⏳ Формирую аналитику клиента…"); err != nil {
			return err
		}
		return b.sendClientAnalytics(ctx, chatID, parts[2])
	default:
		return b.sendMenu(ctx, chatID, "Выберите действие в панели управления:")
	}
}

func (b *Bot) handleGrantCallback(ctx context.Context, chatID, adminID int64, value string, parts []string) error {
	switch value {
	case "start":
		b.setState(chatID, adminState{Action: "grant", Stage: "select_phone"})
		return b.sendUserPicker(ctx, chatID, "grant")
	case "manual":
		b.setState(chatID, adminState{Action: "grant", Stage: "input_phone"})
		return b.askForPhone(ctx, chatID, "Введите номер телефона или нажмите «📱 Отправить контакт»:")
	case "phone":
		if len(parts) < 3 || subscriptions.ValidatePhone(parts[2]) != nil {
			return b.sendUserPicker(ctx, chatID, "grant")
		}
		b.setState(chatID, adminState{Action: "grant", Stage: "select_duration", Phone: subscriptions.NormalizePhone(parts[2])})
		return b.sendDurationPicker(ctx, chatID)
	case "duration":
		if len(parts) < 3 {
			return b.sendDurationPicker(ctx, chatID)
		}
		days, err := strconv.Atoi(parts[2])
		if err != nil || days <= 0 || days > 3650 {
			return b.sendDurationPicker(ctx, chatID)
		}
		state, ok := b.getState(chatID)
		if !ok || state.Action != "grant" || state.Phone == "" {
			return b.sendMenu(ctx, chatID, "Начните с кнопки «Выдать доступ».")
		}
		state.Stage = "select_plan"
		state.DurationDays = days
		b.setState(chatID, state)
		return b.sendPlanPicker(ctx, chatID)
	case "duration-manual":
		state, ok := b.getState(chatID)
		if !ok || state.Action != "grant" || state.Phone == "" {
			return b.sendMenu(ctx, chatID, "Начните с кнопки «Выдать доступ».")
		}
		state.Stage = "input_duration"
		b.setState(chatID, state)
		return b.askForDuration(ctx, chatID)
	case "plan":
		if len(parts) < 3 || (parts[2] != "standard" && parts[2] != "max") {
			return b.sendPlanPicker(ctx, chatID)
		}
		state, ok := b.getState(chatID)
		if !ok || state.Action != "grant" || state.Phone == "" || state.DurationDays == 0 {
			return b.sendMenu(ctx, chatID, "Начните с кнопки «Выдать доступ».")
		}
		state.Stage = "confirm"
		state.Plan = parts[2]
		b.setState(chatID, state)
		return b.sendGrantConfirmation(ctx, chatID, state)
	case "confirm":
		state, ok := b.getState(chatID)
		if !ok || state.Action != "grant" || state.Stage != "confirm" {
			return b.sendMenu(ctx, chatID, "Эта операция уже завершена. Выберите новое действие:")
		}
		b.clearState(chatID)
		if err := b.handleGrant(ctx, chatID, adminID, []string{state.Phone, fmt.Sprintf("%dd", state.DurationDays), state.Plan}); err != nil {
			return err
		}
		return b.sendMenu(ctx, chatID, "")
	default:
		return b.sendMenu(ctx, chatID, "Выберите действие в панели управления:")
	}
}

func (b *Bot) handleStatusCallback(ctx context.Context, chatID int64, value string, parts []string) error {
	switch value {
	case "start":
		b.setState(chatID, adminState{Action: "status", Stage: "select_phone"})
		return b.sendUserPicker(ctx, chatID, "status")
	case "manual":
		b.setState(chatID, adminState{Action: "status", Stage: "input_phone"})
		return b.askForPhone(ctx, chatID, "Введите номер телефона или нажмите «📱 Отправить контакт»:")
	case "phone":
		if len(parts) < 3 {
			return b.sendUserPicker(ctx, chatID, "status")
		}
		b.clearState(chatID)
		if err := b.handleStatus(ctx, chatID, []string{parts[2]}); err != nil {
			return err
		}
		return b.sendMenu(ctx, chatID, "")
	default:
		return b.sendMenu(ctx, chatID, "Выберите действие в панели управления:")
	}
}

func (b *Bot) handleRevokeCallback(ctx context.Context, chatID int64, value string, parts []string) error {
	switch value {
	case "start":
		b.setState(chatID, adminState{Action: "revoke", Stage: "select_phone"})
		return b.sendUserPicker(ctx, chatID, "revoke")
	case "manual":
		b.setState(chatID, adminState{Action: "revoke", Stage: "input_phone"})
		return b.askForPhone(ctx, chatID, "Введите номер телефона или нажмите «📱 Отправить контакт»:")
	case "phone":
		if len(parts) < 3 {
			return b.sendUserPicker(ctx, chatID, "revoke")
		}
		state := adminState{Action: "revoke", Stage: "confirm", Phone: parts[2]}
		b.setState(chatID, state)
		return b.sendRevokeConfirmation(ctx, chatID, state.Phone)
	case "confirm":
		state, ok := b.getState(chatID)
		if !ok || state.Action != "revoke" || state.Stage != "confirm" {
			return b.sendMenu(ctx, chatID, "Эта операция уже завершена. Выберите новое действие:")
		}
		b.clearState(chatID)
		if err := b.handleRevoke(ctx, chatID, []string{state.Phone}); err != nil {
			return err
		}
		return b.sendMenu(ctx, chatID, "")
	default:
		return b.sendMenu(ctx, chatID, "Выберите действие в панели управления:")
	}
}

func (b *Bot) handleFlowInput(ctx context.Context, chatID, adminID int64, input string) (bool, error) {
	state, ok := b.getState(chatID)
	if !ok {
		return false, nil
	}
	input = strings.TrimSpace(input)
	if input == "↩️ Отмена" || input == "Отмена" {
		b.clearState(chatID)
		return true, b.sendMenu(ctx, chatID, "Операция отменена.")
	}

	switch state.Stage {
	case "input_phone":
		phone := subscriptions.NormalizePhone(input)
		if err := subscriptions.ValidatePhone(phone); err != nil {
			return true, b.askForPhone(ctx, chatID, "Номер не распознан. Используйте формат +996700000001 или отправьте контакт:")
		}
		state.Phone = phone
		if state.Action == "grant" {
			state.Stage = "select_duration"
			b.setState(chatID, state)
			return true, b.sendDurationPicker(ctx, chatID)
		}
		if state.Action == "analytics" {
			b.clearState(chatID)
			if err := b.api.sendMessage(ctx, chatID, "⏳ Формирую аналитику клиента…"); err != nil {
				return true, err
			}
			return true, b.sendClientAnalytics(ctx, chatID, phone)
		}
		b.setState(chatID, state)
		if state.Action == "status" {
			b.clearState(chatID)
			if err := b.handleStatus(ctx, chatID, []string{phone}); err != nil {
				return true, err
			}
			return true, b.sendMenu(ctx, chatID, "")
		}
		state.Stage = "confirm"
		b.setState(chatID, state)
		return true, b.sendRevokeConfirmation(ctx, chatID, phone)
	case "input_duration":
		days, err := subscriptions.ParseDuration(input)
		if err != nil {
			return true, b.askForDuration(ctx, chatID)
		}
		state.DurationDays = days
		state.Stage = "select_plan"
		b.setState(chatID, state)
		return true, b.sendPlanPicker(ctx, chatID)
	default:
		return true, b.api.sendMessageWithMarkup(ctx, chatID, "Используйте кнопки на экране.", mainMenuMarkup())
	}
}

func (b *Bot) sendMenu(ctx context.Context, chatID int64, intro string) error {
	text := "Панель управления STROY"
	if intro != "" {
		text = intro + "\n\n" + text
	}
	return b.api.sendMessageWithMarkup(ctx, chatID, text, mainMenuMarkup())
}

func (b *Bot) sendUserPicker(ctx context.Context, chatID int64, action string) error {
	operationCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	users, err := subscriptions.ListUsers(operationCtx, b.db.Pool, 20)
	if action == "revoke" {
		users, err = subscriptions.ListUsersWithAccess(operationCtx, b.db.Pool, 20)
	}
	if err != nil {
		return b.api.sendMessage(ctx, chatID, "Не удалось загрузить список пользователей.")
	}

	title := "Выберите пользователя:"
	if action == "analytics" {
		title = "Выберите клиента для аналитики:"
	}
	if action == "revoke" {
		title = "Выберите пользователя для отзыва доступа:"
	}
	markup := inlineKeyboardMarkup{}
	for _, user := range users {
		markup.InlineKeyboard = append(markup.InlineKeyboard, []inlineKeyboardButton{{
			Text:         userButtonText(user),
			CallbackData: action + ":phone:" + user.Phone,
		}})
	}
	markup.InlineKeyboard = append(markup.InlineKeyboard,
		[]inlineKeyboardButton{{Text: "✍️ Ввести номер", CallbackData: action + ":manual"}},
		[]inlineKeyboardButton{{Text: "↩️ Назад", CallbackData: "menu"}},
	)
	return b.api.sendMessageWithMarkup(ctx, chatID, title, markup)
}

func (b *Bot) askForPhone(ctx context.Context, chatID int64, text string) error {
	return b.api.sendMessageWithMarkup(ctx, chatID, text, phoneReplyKeyboard())
}

func (b *Bot) askForDuration(ctx context.Context, chatID int64) error {
	return b.api.sendMessageWithMarkup(ctx, chatID, "Введите срок: например 30, 90 или 365 дней. Можно также 3m или 1y.", cancelReplyKeyboard())
}

func (b *Bot) sendDurationPicker(ctx context.Context, chatID int64) error {
	return b.api.sendMessageWithMarkup(ctx, chatID, "На какой срок выдать доступ?", durationKeyboard())
}

func (b *Bot) sendPlanPicker(ctx context.Context, chatID int64) error {
	return b.api.sendMessageWithMarkup(ctx, chatID, "Выберите тариф:", planKeyboard())
}

func (b *Bot) sendGrantConfirmation(ctx context.Context, chatID int64, state adminState) error {
	planName := "Стандартный"
	if state.Plan == "max" {
		planName = "Максимальный"
	}
	text := fmt.Sprintf("Проверьте данные:\n\nТелефон: %s\nСрок: %s\nТариф: %s\n\nВыдать доступ?", state.Phone, humanDuration(state.DurationDays), planName)
	return b.api.sendMessageWithMarkup(ctx, chatID, text, confirmKeyboard("grant"))
}

func (b *Bot) sendRevokeConfirmation(ctx context.Context, chatID int64, phone string) error {
	operationCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	status, err := subscriptions.LoadStatus(operationCtx, b.db.Pool, phone)
	if err != nil {
		return b.api.sendMessage(ctx, chatID, userFacingError(err))
	}
	text := fmt.Sprintf("Телефон: %s\nСтатус: %s\nТариф: %s\n\nТочно отозвать доступ?", status.Phone, status.Status, status.PlanCode)
	if !status.UserExists && status.PendingGrantCount == 0 {
		text = fmt.Sprintf("Для %s активный или ожидающий доступ не найден.\n\nВсё равно продолжить?", status.Phone)
	}
	return b.api.sendMessageWithMarkup(ctx, chatID, text, confirmKeyboard("revoke"))
}

func (b *Bot) sendClientAnalytics(ctx context.Context, chatID int64, phone string) error {
	phone = subscriptions.NormalizePhone(phone)
	if err := subscriptions.ValidatePhone(phone); err != nil {
		return b.api.sendMessage(ctx, chatID, userFacingError(err))
	}
	operationCtx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	stats, err := analytics.LoadClientStats(operationCtx, b.db.Pool, phone)
	if errors.Is(err, analytics.ErrClientNotFound) {
		return b.api.sendMessageWithMarkup(ctx, chatID, "Клиент с таким номером ещё не зарегистрирован.", mainMenuMarkup())
	}
	if err != nil {
		slog.ErrorContext(ctx, "client analytics failed", "error", err)
		return b.api.sendMessageWithMarkup(ctx, chatID, "Не удалось сформировать аналитику клиента.", mainMenuMarkup())
	}

	name := stats.Name
	if name == "" {
		name = "Без имени"
	}
	subscription := "не оформлена"
	if stats.SubscriptionState != "" {
		subscription = subscriptionLabel(stats.SubscriptionPlan, stats.SubscriptionState)
		if stats.SubscriptionEnds != nil {
			subscription += " до " + formatTime(*stats.SubscriptionEnds)
		}
	}

	var costs strings.Builder
	if len(stats.CostTotals) == 0 {
		costs.WriteString("нет записей")
	} else {
		for index, total := range stats.CostTotals {
			if index > 0 {
				costs.WriteString("\n")
			}
			fmt.Fprintf(&costs, "%s: %s (%d записей)", total.Currency, total.Amount, total.Entries)
		}
	}

	text := fmt.Sprintf(
		"📈 Аналитика клиента\n\n"+
			"Клиент: %s\n"+
			"Телефон: %s\n"+
			"Роль: %s\n"+
			"Зарегистрирован: %s\n"+
			"Подписка: %s\n\n"+
			"🏗 Объекты\n"+
			"Всего: %d\n"+
			"Активные: %d\n"+
			"В архиве: %d\n\n"+
			"👥 Участники команды: %d\n"+
			"💰 Расходные записи: %d\n"+
			"Суммы расходов:\n%s\n\n"+
			"📝 Ежедневные отчёты: %d\n"+
			"✅ Задачи выполнены: %d из %d\n"+
			"📂 Файлы и документы: %d",
		name,
		stats.Phone,
		roleLabel(stats.Role),
		formatTime(stats.RegisteredAt),
		subscription,
		stats.ObjectsTotal,
		stats.ObjectsActive,
		stats.ObjectsArchived,
		stats.TeamMembers,
		stats.CostEntries,
		costs.String(),
		stats.ReportCount,
		stats.DoneTaskCount,
		stats.TaskCount,
		stats.FileCount,
	)
	if len(stats.Projects) == 0 {
		text += "\n\n🏗 Объекты клиента: пока нет."
		return b.api.sendMessageWithMarkup(ctx, chatID, text, mainMenuMarkup())
	}
	if err := b.api.sendMessage(ctx, chatID, text); err != nil {
		return err
	}
	return b.sendProjectList(ctx, chatID, stats.Projects)
}

func (b *Bot) sendProjectList(ctx context.Context, chatID int64, projects []analytics.ProjectSummary) error {
	const maxMessageLength = 3500
	var chunk strings.Builder
	chunk.WriteString("🏗 Объекты клиента:\n\n")
	for index, project := range projects {
		entry := fmt.Sprintf(
			"%d. %s\nСтатус: %s\n",
			index+1,
			project.Name,
			projectStatusLabel(project.Status),
		)
		if project.Address != "" {
			entry += "Адрес: " + project.Address + "\n"
		}
		entry += fmt.Sprintf("Бюджет: %s %s\nСоздан: %s\n\n", project.Budget, project.Currency, formatTime(project.CreatedAt))
		if chunk.Len()+len(entry) > maxMessageLength && chunk.Len() > len("🏗 Объекты клиента:\n\n") {
			if err := b.api.sendMessage(ctx, chatID, chunk.String()); err != nil {
				return err
			}
			chunk.Reset()
			chunk.WriteString("🏗 Объекты клиента (продолжение):\n\n")
		}
		chunk.WriteString(entry)
	}
	return b.api.sendMessageWithMarkup(ctx, chatID, chunk.String(), mainMenuMarkup())
}

func projectStatusLabel(status string) string {
	switch status {
	case "active":
		return "активный"
	case "archived":
		return "в архиве"
	default:
		return status
	}
}

func subscriptionLabel(plan, status string) string {
	planName := plan
	if plan == "standard" {
		planName = "Стандартный"
	} else if plan == "max" {
		planName = "Максимальный"
	}
	statusName := status
	switch status {
	case "active":
		statusName = "активна"
	case "trialing":
		statusName = "пробный период"
	case "canceled":
		statusName = "отменена"
	}
	if planName == "" {
		return statusName
	}
	return planName + ", " + statusName
}

func roleLabel(role string) string {
	switch role {
	case "owner":
		return "владелец"
	case "manager":
		return "менеджер"
	case "worker":
		return "рабочий"
	case "viewer":
		return "наблюдатель"
	default:
		return role
	}
}

func (b *Bot) getState(chatID int64) (adminState, bool) {
	b.statesMu.Lock()
	defer b.statesMu.Unlock()
	state, ok := b.states[chatID]
	return state, ok
}

func (b *Bot) setState(chatID int64, state adminState) {
	b.statesMu.Lock()
	defer b.statesMu.Unlock()
	b.states[chatID] = state
}

func (b *Bot) clearState(chatID int64) {
	b.statesMu.Lock()
	defer b.statesMu.Unlock()
	delete(b.states, chatID)
}

func (b *Bot) handleGrant(ctx context.Context, chatID, adminID int64, args []string) error {
	if len(args) < 2 || len(args) > 3 {
		return b.api.sendMessage(ctx, chatID, "Формат: /grant +996700000001 3m [standard|max]\nМожно также: 30d, 90d, 1y или просто число дней.")
	}
	days, err := subscriptions.ParseDuration(args[1])
	if err != nil {
		return b.api.sendMessage(ctx, chatID, err.Error())
	}
	plan := "standard"
	if len(args) == 3 {
		plan = strings.ToLower(strings.TrimSpace(args[2]))
	}

	operationCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tx, err := b.db.Pool.Begin(operationCtx)
	if err != nil {
		return b.api.sendMessage(ctx, chatID, "Не удалось начать операцию с базой данных.")
	}
	defer tx.Rollback(operationCtx)
	grant, err := subscriptions.GrantByPhone(operationCtx, tx, args[0], plan, days, strconv.FormatInt(adminID, 10))
	if err != nil {
		return b.api.sendMessage(ctx, chatID, userFacingError(err))
	}
	if err := tx.Commit(operationCtx); err != nil {
		return b.api.sendMessage(ctx, chatID, "Не удалось сохранить доступ.")
	}

	planName := "Стандартный"
	if plan == "max" {
		planName = "Максимальный"
	}
	if grant.Status == "pending" {
		return b.api.sendMessage(ctx, chatID, fmt.Sprintf(
			"Готово. Для %s создан доступ на %d дней, тариф «%s». Пользователь ещё не зарегистрирован — доступ активируется при первом входе по этому номеру.",
			grant.Phone, grant.DurationDays, planName,
		))
	}
	return b.api.sendMessage(ctx, chatID, fmt.Sprintf(
		"Готово. Для %s выдан доступ на %d дней, тариф «%s». Действует до %s.",
		grant.Phone, grant.DurationDays, planName, formatTime(*grant.EndsAt),
	))
}

func (b *Bot) handleStatus(ctx context.Context, chatID int64, args []string) error {
	if len(args) != 1 {
		return b.api.sendMessage(ctx, chatID, "Формат: /status +996700000001")
	}
	operationCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	status, err := subscriptions.LoadStatus(operationCtx, b.db.Pool, args[0])
	if err != nil {
		return b.api.sendMessage(ctx, chatID, userFacingError(err))
	}
	if !status.UserExists {
		return b.api.sendMessage(ctx, chatID, fmt.Sprintf("Пользователь %s ещё не зарегистрирован. Ожидающих выдач: %d.", status.Phone, status.PendingGrantCount))
	}
	end := "нет"
	if status.CurrentPeriodEnd != nil {
		end = formatTime(*status.CurrentPeriodEnd)
	}
	return b.api.sendMessage(ctx, chatID, fmt.Sprintf(
		"Телефон: %s\nСтатус: %s\nТариф: %s\nДоступ до: %s\nОжидающих выдач: %d",
		status.Phone, status.Status, status.PlanCode, end, status.PendingGrantCount,
	))
}

func (b *Bot) handleRevoke(ctx context.Context, chatID int64, args []string) error {
	if len(args) != 1 {
		return b.api.sendMessage(ctx, chatID, "Формат: /revoke +996700000001")
	}
	operationCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	tx, err := b.db.Pool.Begin(operationCtx)
	if err != nil {
		return b.api.sendMessage(ctx, chatID, "Не удалось начать операцию с базой данных.")
	}
	defer tx.Rollback(operationCtx)
	changed, err := subscriptions.RevokeByPhone(operationCtx, tx, args[0])
	if err != nil {
		return b.api.sendMessage(ctx, chatID, userFacingError(err))
	}
	if err := tx.Commit(operationCtx); err != nil {
		return b.api.sendMessage(ctx, chatID, "Не удалось сохранить отзыв доступа.")
	}
	if !changed {
		return b.api.sendMessage(ctx, chatID, "Активный или ожидающий доступ для этого номера не найден.")
	}
	return b.api.sendMessage(ctx, chatID, fmt.Sprintf("Доступ для %s отозван.", subscriptions.NormalizePhone(args[0])))
}

func (b *telegramAPI) getUpdates(ctx context.Context, offset int64, timeout int) ([]update, error) {
	var result []update
	err := b.call(ctx, "getUpdates", map[string]any{
		"offset":          offset,
		"timeout":         timeout,
		"allowed_updates": []string{"message", "callback_query"},
	}, &result)
	return result, err
}

func (b *telegramAPI) sendMessage(ctx context.Context, chatID int64, text string) error {
	return b.sendMessageWithMarkup(ctx, chatID, text, nil)
}

func (b *telegramAPI) sendMessageWithMarkup(ctx context.Context, chatID int64, text string, markup any) error {
	return b.call(ctx, "sendMessage", sendMessageRequest{
		ChatID:      chatID,
		Text:        text,
		ReplyMarkup: markup,
	}, nil)
}

func (b *telegramAPI) answerCallbackQuery(ctx context.Context, queryID string) error {
	return b.call(ctx, "answerCallbackQuery", map[string]any{
		"callback_query_id": queryID,
	}, nil)
}

func (b *telegramAPI) setMyCommands(ctx context.Context, commands []botCommand, scope botCommandScope) error {
	return b.call(ctx, "setMyCommands", map[string]any{
		"commands": commands,
		"scope":    scope,
	}, nil)
}

func (b *telegramAPI) call(ctx context.Context, method string, payload any, result any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("encode telegram request: %w", err)
	}
	endpoint := b.base() + "/bot" + b.token + "/" + method
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create telegram request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	response, err := b.client.Do(req)
	if err != nil {
		return fmt.Errorf("telegram request failed: %w", err)
	}
	defer response.Body.Close()
	responseBody, err := io.ReadAll(io.LimitReader(response.Body, 2<<20))
	if err != nil {
		return fmt.Errorf("read telegram response: %w", err)
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		return fmt.Errorf("telegram returned HTTP %d", response.StatusCode)
	}
	var envelope apiEnvelope[json.RawMessage]
	if err := json.Unmarshal(responseBody, &envelope); err != nil {
		return fmt.Errorf("decode telegram response: %w", err)
	}
	if !envelope.OK {
		if envelope.Description == "" {
			return errors.New("telegram API request failed")
		}
		return fmt.Errorf("telegram API request failed: %s", envelope.Description)
	}
	if result == nil || len(envelope.Result) == 0 {
		return nil
	}
	if err := json.Unmarshal(envelope.Result, result); err != nil {
		return fmt.Errorf("decode telegram result: %w", err)
	}
	return nil
}

func mainMenuMarkup() inlineKeyboardMarkup {
	return inlineKeyboardMarkup{InlineKeyboard: [][]inlineKeyboardButton{
		{{Text: "🟢 Выдать доступ", CallbackData: "grant:start"}},
		{{Text: "📊 Проверить доступ", CallbackData: "status:start"}},
		{{Text: "📈 Аналитика клиента", CallbackData: "analytics:start"}},
		{{Text: "🔴 Отозвать доступ", CallbackData: "revoke:start"}},
		{{Text: "ℹ️ Помощь", CallbackData: "menu:help"}},
	}}
}

func durationKeyboard() inlineKeyboardMarkup {
	return inlineKeyboardMarkup{InlineKeyboard: [][]inlineKeyboardButton{
		{{Text: "7 дней", CallbackData: "grant:duration:7"}, {Text: "30 дней", CallbackData: "grant:duration:30"}},
		{{Text: "3 месяца", CallbackData: "grant:duration:90"}, {Text: "6 месяцев", CallbackData: "grant:duration:180"}},
		{{Text: "1 год", CallbackData: "grant:duration:365"}},
		{{Text: "✍️ Другой срок", CallbackData: "grant:duration-manual"}},
		{{Text: "↩️ Назад", CallbackData: "grant:start"}},
	}}
}

func planKeyboard() inlineKeyboardMarkup {
	return inlineKeyboardMarkup{InlineKeyboard: [][]inlineKeyboardButton{
		{{Text: "Стандартный", CallbackData: "grant:plan:standard"}},
		{{Text: "Максимальный", CallbackData: "grant:plan:max"}},
		{{Text: "↩️ Назад", CallbackData: "grant:duration:0"}},
	}}
}

func confirmKeyboard(action string) inlineKeyboardMarkup {
	return inlineKeyboardMarkup{InlineKeyboard: [][]inlineKeyboardButton{
		{{Text: "✅ Да, подтвердить", CallbackData: action + ":confirm"}},
		{{Text: "❌ Отмена", CallbackData: "cancel"}},
	}}
}

func phoneReplyKeyboard() replyKeyboardMarkup {
	return replyKeyboardMarkup{
		ResizeKeyboard:  true,
		OneTimeKeyboard: true,
		Keyboard: [][]keyboardButton{
			{{Text: "📱 Отправить контакт", RequestContact: true}},
			{{Text: "↩️ Отмена"}},
		},
	}
}

func cancelReplyKeyboard() replyKeyboardMarkup {
	return replyKeyboardMarkup{
		ResizeKeyboard:  true,
		OneTimeKeyboard: true,
		Keyboard:        [][]keyboardButton{{{Text: "↩️ Отмена"}}},
	}
}

func userButtonText(user subscriptions.UserSummary) string {
	name := strings.TrimSpace(user.Name)
	if name == "" {
		name = "Без имени"
	}
	nameRunes := []rune(name)
	if len(nameRunes) > 28 {
		name = string(nameRunes[:28]) + "…"
	}
	return fmt.Sprintf("%s · %s", name, user.Phone)
}

func humanDuration(days int) string {
	switch days {
	case 7:
		return "7 дней"
	case 30:
		return "30 дней"
	case 90:
		return "3 месяца (90 дней)"
	case 180:
		return "6 месяцев (180 дней)"
	case 365:
		return "1 год (365 дней)"
	default:
		return fmt.Sprintf("%d дней", days)
	}
}

func parseAdminIDs(raw string) (map[int64]struct{}, error) {
	ids := make(map[int64]struct{})
	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		id, err := strconv.ParseInt(item, 10, 64)
		if err != nil || id <= 0 {
			return nil, fmt.Errorf("TELEGRAM_ACCESS_BOT_ADMIN_IDS contains an invalid Telegram ID")
		}
		ids[id] = struct{}{}
	}
	if len(ids) == 0 {
		return nil, errors.New("TELEGRAM_ACCESS_BOT_ADMIN_IDS must contain at least one Telegram ID")
	}
	return ids, nil
}

func splitCommand(text string) (string, []string) {
	fields := strings.Fields(text)
	if len(fields) == 0 {
		return "", nil
	}
	command := strings.TrimPrefix(strings.ToLower(fields[0]), "/")
	if at := strings.IndexByte(command, '@'); at >= 0 {
		command = command[:at]
	}
	return command, fields[1:]
}

func formatTime(value time.Time) string {
	return value.UTC().Format("02.01.2006 15:04 UTC")
}

func userFacingError(err error) string {
	if errors.Is(err, subscriptions.ErrInvalidPhone) {
		return "Некорректный номер телефона. Используйте формат +996700000001."
	}
	return err.Error()
}

func helpText() string {
	return "Команды управления доступом STROY:\n\n" +
		"/grant +996700000001 3m [standard|max] — выдать или продлить доступ\n" +
		"/status +996700000001 — проверить статус\n" +
		"/analytics +996700000001 — аналитика клиента\n" +
		"/revoke +996700000001 — отозвать доступ\n" +
		"/id — показать свой Telegram ID\n\n" +
		"Про сервер:\n\n" +
		"/server — что сейчас со стендом: API, сайт, база, диск, память\n" +
		"/stats — люди, объекты, расходы, подписки, обращения\n" +
		"/containers — состояние контейнеров\n" +
		"/mute 2h — не присылать алерты (30m, 2h, 1d)\n" +
		"/unmute — снова присылать алерты\n\n" +
		"Срок доступа можно указать в днях или месяцах: 30d, 90d, 3m, 6m, 1y."
}
