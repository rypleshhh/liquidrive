// Package alert отправляет предупреждения: в Telegram или, если он не настроен, в лог.
package alert

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Telegram шлёт сообщения через Bot API. Библиотека не нужна: используется только sendMessage.
type Telegram struct {
	http   *http.Client
	token  string
	chatID string
}

func NewTelegram(token, chatID string) *Telegram {
	return &Telegram{http: &http.Client{Timeout: 15 * time.Second}, token: token, chatID: chatID}
}

func (t *Telegram) Notify(ctx context.Context, text string) error {
	form := url.Values{"chat_id": {t.chatID}, "text": {text}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"https://api.telegram.org/bot"+t.token+"/sendMessage", strings.NewReader(form.Encode()))
	if err != nil {
		return fmt.Errorf("telegram request: %w", err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := t.http.Do(req)
	if err != nil {
		// ошибка net/http содержит URL, а в нём токен
		return fmt.Errorf("telegram send: %w", redact(err, t.token))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("telegram send: status %d: %s", resp.StatusCode, body)
	}
	return nil
}

// Log пишет предупреждения в лог, когда Telegram не настроен.
type Log struct {
	log *slog.Logger
}

func NewLog(log *slog.Logger) *Log { return &Log{log: log} }

func (l *Log) Notify(_ context.Context, text string) error {
	l.log.Warn("alert", "text", text)
	return nil
}

func redact(err error, secret string) error {
	return fmt.Errorf("%s", strings.ReplaceAll(err.Error(), secret, "<token>"))
}
