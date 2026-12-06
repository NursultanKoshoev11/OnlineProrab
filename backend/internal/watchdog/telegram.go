package watchdog

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// Telegram is the smallest Bot API client that does what the watchdog needs:
// send a message, and read the commands typed back. Pulling in a bot
// framework for two endpoints would be a dependency with nothing to show
// for it.
type Telegram struct {
	Token  string
	ChatID string
	HTTP   *http.Client
	// BaseURL defaults to the public Bot API; tests point it at a stub.
	BaseURL string
}

// Update is one incoming event, trimmed to the fields the bot reads.
type Update struct {
	UpdateID int64 `json:"update_id"`
	Message  *struct {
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
	} `json:"message"`
}

// ChatID reports which chat the update came from, or zero when unknown.
func (u Update) ChatID() int64 {
	if u.Message == nil || u.Message.Chat == nil {
		return 0
	}
	return u.Message.Chat.ID
}

// Text reports the message body, trimmed.
func (u Update) Text() string {
	if u.Message == nil {
		return ""
	}
	return strings.TrimSpace(u.Message.Text)
}

func (t *Telegram) baseURL() string {
	if t.BaseURL != "" {
		return strings.TrimSuffix(t.BaseURL, "/")
	}
	return "https://api.telegram.org"
}

func (t *Telegram) client() *http.Client {
	if t.HTTP != nil {
		return t.HTTP
	}
	return &http.Client{Timeout: 70 * time.Second}
}

// Configured reports whether there is a token and a chat to talk to.
func (t *Telegram) Configured() bool {
	return t != nil && strings.TrimSpace(t.Token) != "" && strings.TrimSpace(t.ChatID) != ""
}

// Send delivers a message to the configured chat. Telegram caps a message at
// 4096 characters, so a long report is split rather than rejected.
func (t *Telegram) Send(ctx context.Context, text string) error {
	if !t.Configured() {
		return fmt.Errorf("telegram is not configured")
	}
	for _, chunk := range splitMessage(text, 3900) {
		if err := t.sendOne(ctx, chunk); err != nil {
			return err
		}
	}
	return nil
}

func (t *Telegram) sendOne(ctx context.Context, text string) error {
	payload := map[string]any{
		"chat_id":                  t.ChatID,
		"text":                     text,
		"parse_mode":               "HTML",
		"disable_web_page_preview": true,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		t.baseURL()+"/bot"+t.Token+"/sendMessage", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := t.client().Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 400))
		return fmt.Errorf("telegram ответил %d: %s", resp.StatusCode, strings.TrimSpace(string(snippet)))
	}
	return nil
}

// Updates long-polls for new messages. It returns the updates and the offset
// to pass next time, so a crash replays at most one batch.
func (t *Telegram) Updates(ctx context.Context, offset int64, waitSeconds int) ([]Update, int64, error) {
	if strings.TrimSpace(t.Token) == "" {
		return nil, offset, fmt.Errorf("telegram token is empty")
	}
	url := fmt.Sprintf("%s/bot%s/getUpdates?timeout=%d&allowed_updates=%s",
		t.baseURL(), t.Token, waitSeconds, `["message"]`)
	if offset > 0 {
		url += "&offset=" + strconv.FormatInt(offset, 10)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, offset, err
	}
	resp, err := t.client().Do(req)
	if err != nil {
		return nil, offset, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 400))
		return nil, offset, fmt.Errorf("telegram ответил %d: %s", resp.StatusCode, strings.TrimSpace(string(snippet)))
	}

	var decoded struct {
		OK     bool     `json:"ok"`
		Result []Update `json:"result"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&decoded); err != nil {
		return nil, offset, err
	}
	if !decoded.OK {
		return nil, offset, fmt.Errorf("telegram вернул ok=false")
	}

	next := offset
	for _, u := range decoded.Result {
		if u.UpdateID >= next {
			next = u.UpdateID + 1
		}
	}
	return decoded.Result, next, nil
}

// splitMessage breaks text on line boundaries so a long report stays
// readable instead of being cut mid-word. A single line longer than the
// limit is cut by runes, because Telegram would refuse the whole message
// otherwise.
func splitMessage(text string, limit int) []string {
	if limit <= 0 || len([]rune(text)) <= limit {
		return []string{text}
	}

	var out []string
	var current []rune
	flush := func() {
		if len(current) > 0 {
			out = append(out, string(current))
			current = nil
		}
	}

	for _, line := range strings.Split(text, "\n") {
		for _, piece := range hardSplit([]rune(line), limit) {
			if len(current) > 0 && len(current)+len(piece)+1 > limit {
				flush()
			}
			if len(current) > 0 {
				current = append(current, '\n')
			}
			current = append(current, piece...)
		}
	}
	flush()
	if len(out) == 0 {
		return []string{""}
	}
	return out
}

// hardSplit cuts an overlong line into limit-sized runs of runes.
func hardSplit(line []rune, limit int) [][]rune {
	if len(line) <= limit {
		return [][]rune{line}
	}
	var out [][]rune
	for len(line) > limit {
		out = append(out, line[:limit])
		line = line[limit:]
	}
	if len(line) > 0 {
		out = append(out, line)
	}
	return out
}
