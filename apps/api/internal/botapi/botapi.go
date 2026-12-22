// Package botapi sends messages through a Telegram bot or a Zalo Bot
// (bot.zaloplatforms.com). Both take JSON at <base>/bot<token>/<method> and
// answer {"ok":…,"result":…,"description":…}.
package botapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
)

const (
	Telegram = "telegram"
	Zalo     = "zalo"
)

// Endpoints are overridden by XPANEL_TELEGRAM_ENDPOINT / XPANEL_ZALO_ENDPOINT in tests.
var Endpoints = map[string]string{
	Telegram: "https://api.telegram.org",
	Zalo:     "https://bot-api.zaloplatforms.com",
}

func init() {
	for ch, env := range map[string]string{Telegram: "XPANEL_TELEGRAM_ENDPOINT", Zalo: "XPANEL_ZALO_ENDPOINT"} {
		if v := os.Getenv(env); v != "" {
			Endpoints[ch] = strings.TrimRight(v, "/")
		}
	}
}

// Zalo refuses texts over 2000 characters; Telegram takes 4096.
const maxText = 1900

var (
	telegramToken = regexp.MustCompile(`^\d{5,20}:[A-Za-z0-9_-]{20,100}$`)
	// Only characters that cannot change the request path.
	zaloToken    = regexp.MustCompile(`^[A-Za-z0-9:_-]{10,300}$`)
	telegramChat = regexp.MustCompile(`^(-?\d{1,20}|@[A-Za-z0-9_]{5,32})$`)
	zaloChat     = regexp.MustCompile(`^[A-Za-z0-9_-]{4,100}$`)
)

func ValidToken(channel, t string) bool {
	return channel == Telegram && telegramToken.MatchString(t) || channel == Zalo && zaloToken.MatchString(t)
}

func ValidChat(channel, id string) bool {
	return channel == Telegram && telegramChat.MatchString(id) || channel == Zalo && zaloChat.MatchString(id)
}

// Error is a refusal by the bot service. Code follows HTTP status codes.
type Error struct {
	Code        int
	Description string
}

func (e *Error) Error() string { return fmt.Sprintf("%s (mã %d)", e.Description, e.Code) }

var client = &http.Client{
	Timeout: 20 * time.Second,
	// The token is part of the path: never carry it to another address.
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func call(ctx context.Context, channel, token, method string, in, out any) error {
	base, ok := Endpoints[channel]
	if !ok || !ValidToken(channel, token) {
		return errors.New("bot token không hợp lệ")
	}
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/bot"+token+"/"+method, bytes.NewReader(body))
	if err != nil {
		return errors.New("không tạo được yêu cầu")
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := client.Do(req)
	if err != nil {
		// url.Error prints the address, which contains the token.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("không kết nối được máy chủ bot: %w", err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return errors.New("không đọc được trả lời của máy chủ bot")
	}
	var r struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		Description string          `json:"description"`
		ErrorCode   int             `json:"error_code"`
	}
	if json.Unmarshal(raw, &r) != nil {
		return &Error{Code: res.StatusCode, Description: "máy chủ bot trả lời không đúng định dạng"}
	}
	if !r.OK {
		if r.ErrorCode == 0 {
			r.ErrorCode = res.StatusCode
		}
		d := strings.ReplaceAll(r.Description, token, "***")
		if d == "" {
			d = "máy chủ bot từ chối"
		}
		return &Error{Code: r.ErrorCode, Description: cut(d, 300)}
	}
	if out != nil && len(r.Result) > 0 {
		return json.Unmarshal(r.Result, out)
	}
	return nil
}

// Send delivers a plain-text message.
func Send(ctx context.Context, channel, token, chat, text string) error {
	if !ValidChat(channel, chat) {
		return errors.New("chat ID không hợp lệ")
	}
	return call(ctx, channel, token, "sendMessage", map[string]any{"chat_id": chat, "text": cut(text, maxText)}, nil)
}

// cut shortens s to at most n UTF-16 units, the way both services count.
func cut(s string, n int) string {
	used := 0
	for i, r := range s {
		w := 1
		if r > 0xFFFF {
			w = 2
		}
		if used+w > n-1 && len(s) > i+len(string(r)) {
			return s[:i] + "…"
		}
		used += w
	}
	return s
}

// Chat is a conversation that recently wrote to the bot.
type Chat struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type tgMessage struct {
	Chat struct {
		ID        int64  `json:"id"`
		Title     string `json:"title"`
		Username  string `json:"username"`
		FirstName string `json:"first_name"`
		LastName  string `json:"last_name"`
	} `json:"chat"`
}

type zaloMessage struct {
	Message struct {
		From struct {
			DisplayName string `json:"display_name"`
		} `json:"from"`
		Chat struct {
			ID   string `json:"id"`
			Type string `json:"chat_type"`
		} `json:"chat"`
	} `json:"message"`
}

// Chats lists who wrote to the bot lately, so the user can pick a chat ID.
func Chats(ctx context.Context, channel, token string) ([]Chat, error) {
	out := []Chat{}
	add := func(id, name string) {
		for _, c := range out {
			if c.ID == id {
				return
			}
		}
		out = append(out, Chat{ID: id, Name: cut(strings.TrimSpace(name), 100)})
	}
	if channel == Telegram {
		var ups []struct {
			Message     *tgMessage `json:"message"`
			ChannelPost *tgMessage `json:"channel_post"`
			Member      *tgMessage `json:"my_chat_member"`
		}
		if err := call(ctx, channel, token, "getUpdates", map[string]any{"timeout": 0}, &ups); err != nil {
			return nil, err
		}
		for i := len(ups) - 1; i >= 0; i-- { // newest first
			for _, m := range []*tgMessage{ups[i].Message, ups[i].ChannelPost, ups[i].Member} {
				if m == nil || m.Chat.ID == 0 {
					continue
				}
				name := m.Chat.Title
				if name == "" {
					name = m.Chat.FirstName + " " + m.Chat.LastName
				}
				if strings.TrimSpace(name) == "" {
					name = m.Chat.Username
				}
				add(fmt.Sprint(m.Chat.ID), name)
			}
		}
		return out, nil
	}
	// Zalo waits for one message and answers with a single event; 408 = none came.
	var raw json.RawMessage
	err := call(ctx, channel, token, "getUpdates", map[string]any{"timeout": "10"}, &raw)
	var be *Error
	if errors.As(err, &be) && be.Code == http.StatusRequestTimeout {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	var many []zaloMessage
	var one zaloMessage
	if json.Unmarshal(raw, &many) != nil {
		many = nil
		if json.Unmarshal(raw, &one) == nil {
			many = append(many, one)
		}
	}
	for _, m := range many {
		if ValidChat(Zalo, m.Message.Chat.ID) {
			name := m.Message.From.DisplayName
			if m.Message.Chat.Type == "GROUP" {
				name = "Nhóm (" + name + ")"
			}
			add(m.Message.Chat.ID, name)
		}
	}
	return out, nil
}
