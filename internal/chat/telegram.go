package chat

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

// A line is a bot at a chat service, in its private chat with the user. Chats,
// threads and messages are known by what the service calls them.
type line interface {
	// Open signs in, and says who the bot is.
	Open(ctx context.Context) (me, error)
	// Next waits for what came after from, and says where to go on.
	Next(ctx context.Context, from int64) ([]said, int64, error)
	// Send gives the message's ID.
	Send(ctx context.Context, chat string, m message) (string, error)
	// Edit changes one: its text, and its buttons to those given.
	Edit(ctx context.Context, chat, id string, m message) error
	// Topic makes a thread.
	Topic(ctx context.Context, chat, name string) (string, error)
	// Busy shows the user for some seconds that an answer is on its way, and
	// Pressed that their button arrived, with a few words.
	Busy(ctx context.Context, chat, thread string) error
	Pressed(ctx context.Context, press, text string) error
	// Commands says which there are.
	Commands(ctx context.Context, chat string, all [][2]string) error
}

type me struct {
	ID, Name, Link string
	Topics         bool // it can make threads
	Loose          bool // and so does each message outside of one
}

// said is a message from somebody, or with Press, a button of Message.
type said struct {
	Who, Name string
	Chat      string // "" unless it's a private one, with Who
	Thread    string
	Message   string
	To        string // the message it replies to
	Text      string
	Other     bool // it has something besides text
	Press     string
}

// message is one to send: Text with Markdown's **, ` and ```, then Screen as
// it is.
type message struct {
	Thread, To string
	Text       string
	Screen     string
	Buttons    [][]button
	Quiet      bool // the phone makes no sound
}

type button struct{ Text, Do string }

// mostText is how long a message may be, in the service's count, with room
// for what goes around it.
const mostText = 3600

var (
	errNoThread = errors.New("the topic is gone")
	errLeft     = errors.New("you stopped the bot in Telegram: open it there and press Start again")
	errSame     = errors.New("nothing changed in it")
)

// telegram is Telegram's Bot API.
type telegram struct {
	base, key string
	http      *http.Client
}

const pollFor = 50 * time.Second

func newTelegram(base, key string) *telegram {
	return &telegram{base: cmp.Or(base, "https://api.telegram.org"), key: key, http: &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, // the key is in the address
	}}
}

// refused is an answer that isn't a yes.
type refused struct {
	Code int
	Text string
	wait time.Duration
}

func (r *refused) Error() string { return "Telegram says: " + r.Text }

func (t *telegram) call(ctx context.Context, method string, in, out any) error {
	for try := 0; ; try++ {
		err := t.once(ctx, method, in, out)
		r, ok := errors.AsType[*refused](err)
		if !ok || r.Code != http.StatusTooManyRequests || try == 3 || r.wait > time.Minute {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(max(r.wait, time.Second)):
		}
	}
}

func (t *telegram) once(ctx context.Context, method string, in, out any) error {
	most := 30 * time.Second
	if method == "getUpdates" {
		most += pollFor
	}
	ctx, cancel := context.WithTimeout(ctx, most)
	defer cancel()
	b, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.base+"/bot"+url.PathEscape(t.key)+"/"+method, bytes.NewReader(b))
	if err != nil {
		return errors.New("the bot's key makes no address")
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := t.http.Do(req)
	if err != nil {
		if u, ok := errors.AsType[*url.Error](err); ok {
			err = u.Err // without the address: the key is in it
		}
		return fmt.Errorf("can't reach Telegram: %w", err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil {
		return fmt.Errorf("can't reach Telegram: %w", err)
	}
	var a struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		Code        int             `json:"error_code"`
		Description string          `json:"description"`
		Parameters  struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	if err := json.Unmarshal(raw, &a); err != nil {
		return fmt.Errorf("Telegram answered %s, and not in its own words", res.Status)
	}
	if !a.OK {
		r := &refused{Code: a.Code, Text: strings.ReplaceAll(a.Description, t.key, "…"), wait: time.Duration(a.Parameters.RetryAfter) * time.Second}
		low := strings.ToLower(r.Text)
		switch {
		case r.Code == http.StatusForbidden:
			return errLeft
		case r.Code == http.StatusBadRequest && (strings.Contains(low, "thread not found") || strings.Contains(low, "topic_") || strings.Contains(low, "topic not found")):
			return errNoThread
		case r.Code == http.StatusBadRequest && strings.Contains(low, "not modified"):
			return errSame
		}
		return r
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(a.Result, out)
}

// why is an error in words for the user.
func why(err error) string {
	r, ok := errors.AsType[*refused](err)
	switch {
	case !ok:
		return err.Error()
	case r.Code == http.StatusUnauthorized, r.Code == http.StatusNotFound:
		return "Telegram doesn't know the bot's key any more. Sign out, and paste the one BotFather gives you now."
	case r.Code == http.StatusConflict && strings.Contains(r.Text, "webhook"):
		return "Another program gets this bot's messages (by a webhook). Make a bot of its own for agentyard."
	case r.Code == http.StatusConflict:
		return "Another program or computer listens to this bot too. Each needs a bot of its own."
	}
	return r.Error()
}

func (t *telegram) Open(ctx context.Context) (me, error) {
	var u struct {
		ID       int64  `json:"id"`
		Username string `json:"username"`
		Topics   bool   `json:"has_topics_enabled"`
		Loose    bool   `json:"allows_users_to_create_topics"`
	}
	if err := t.call(ctx, "getMe", struct{}{}, &u); err != nil {
		return me{}, errors.New(why(err))
	}
	return me{ID: strconv.FormatInt(u.ID, 10), Name: "@" + u.Username, Link: "https://t.me/" + u.Username, Topics: u.Topics, Loose: u.Topics && u.Loose}, nil
}

type tgUser struct {
	ID       int64  `json:"id"`
	Bot      bool   `json:"is_bot"`
	First    string `json:"first_name"`
	Last     string `json:"last_name"`
	Username string `json:"username"`
}

func (u tgUser) name() string {
	n := strings.TrimSpace(u.First + " " + u.Last)
	if u.Username != "" {
		n = strings.TrimSpace(n + " (@" + u.Username + ")")
	}
	return n
}

type tgMessage struct {
	ID     int64   `json:"message_id"`
	Thread int64   `json:"message_thread_id"`
	From   *tgUser `json:"from"`
	Chat   struct {
		ID   int64  `json:"id"`
		Type string `json:"type"`
	} `json:"chat"`
	Text    string     `json:"text"`
	Caption string     `json:"caption"`
	Reply   *tgMessage `json:"reply_to_message"`
	Topic   *struct{}  `json:"forum_topic_created"`
	Edited  *struct{}  `json:"forum_topic_edited"`
	Closed  *struct{}  `json:"forum_topic_closed"`
	Opened  *struct{}  `json:"forum_topic_reopened"`
	Pinned  *struct{}  `json:"pinned_message"`
}

func (t *telegram) Next(ctx context.Context, from int64) ([]said, int64, error) {
	var got []struct {
		ID      int64      `json:"update_id"`
		Message *tgMessage `json:"message"`
		Press   *struct {
			ID      string     `json:"id"`
			From    tgUser     `json:"from"`
			Message *tgMessage `json:"message"`
			Data    string     `json:"data"`
		} `json:"callback_query"`
	}
	err := t.call(ctx, "getUpdates", map[string]any{"offset": from, "timeout": int(pollFor.Seconds()), "allowed_updates": []string{"message", "callback_query"}}, &got)
	if err != nil {
		return nil, from, err
	}
	var out []said
	for _, u := range got {
		from = max(from, u.ID+1)
		m, who, s := u.Message, tgUser{}, said{}
		switch {
		case u.Press != nil && u.Press.Message != nil:
			m, who = u.Press.Message, u.Press.From
			s.Press, s.Text = u.Press.ID, u.Press.Data
		case m != nil && m.From != nil && m.Topic == nil && m.Edited == nil && m.Closed == nil && m.Opened == nil && m.Pinned == nil:
			who = *m.From
			s.Text, s.Other = cmp.Or(m.Text, m.Caption), m.Text == ""
			// The first message of a topic is what every other there replies to.
			if r := m.Reply; r != nil && r.Topic == nil {
				s.To = strconv.FormatInt(r.ID, 10)
			}
		default:
			continue
		}
		if who.Bot {
			continue
		}
		s.Who, s.Name, s.Message = strconv.FormatInt(who.ID, 10), who.name(), strconv.FormatInt(m.ID, 10)
		if m.Chat.Type == "private" && m.Chat.ID == who.ID {
			s.Chat = strconv.FormatInt(m.Chat.ID, 10)
		}
		if m.Thread != 0 {
			s.Thread = strconv.FormatInt(m.Thread, 10)
		}
		out = append(out, s)
	}
	return out, from, nil
}

func number(s string) int64 { n, _ := strconv.ParseInt(s, 10, 64); return n }

func (t *telegram) body(chat string, m message, plain bool) map[string]any {
	b := map[string]any{"chat_id": number(chat), "link_preview_options": map[string]any{"is_disabled": true}} // a preview has Telegram open what an agent wrote
	if plain {
		b["text"] = strings.TrimSpace(m.Text + "\n\n" + m.Screen)
	} else {
		text := html(m.Text)
		if m.Screen != "" {
			text += "\n<pre>" + escape(m.Screen) + "</pre>"
		}
		b["text"], b["parse_mode"] = text, "HTML"
	}
	rows := [][]map[string]string{}
	for _, r := range m.Buttons {
		row := []map[string]string{}
		for _, x := range r {
			row = append(row, map[string]string{"text": x.Text, "callback_data": x.Do})
		}
		rows = append(rows, row)
	}
	b["reply_markup"] = map[string]any{"inline_keyboard": rows}
	return b
}

// either sends it as it should look, or if Telegram can't read that, as it is.
func (t *telegram) either(ctx context.Context, method, chat string, m message, more map[string]any, out any) error {
	var err error
	for _, plain := range []bool{false, true} {
		b := t.body(chat, m, plain)
		for k, v := range more {
			b[k] = v
		}
		err = t.call(ctx, method, b, out)
		r, ok := errors.AsType[*refused](err)
		if !ok || r.Code != http.StatusBadRequest || !strings.Contains(r.Text, "parse") {
			return err
		}
	}
	return err
}

func (t *telegram) Send(ctx context.Context, chat string, m message) (string, error) {
	more := map[string]any{"disable_notification": m.Quiet}
	if m.Thread != "" {
		more["message_thread_id"] = number(m.Thread)
	}
	if m.To != "" {
		more["reply_parameters"] = map[string]any{"message_id": number(m.To), "allow_sending_without_reply": true}
	}
	var sent tgMessage
	if err := t.either(ctx, "sendMessage", chat, m, more, &sent); err != nil {
		return "", err
	}
	return strconv.FormatInt(sent.ID, 10), nil
}

func (t *telegram) Edit(ctx context.Context, chat, id string, m message) error {
	err := t.either(ctx, "editMessageText", chat, m, map[string]any{"message_id": number(id)}, nil)
	if errors.Is(err, errSame) {
		return nil
	}
	return err
}

func (t *telegram) Topic(ctx context.Context, chat, name string) (string, error) {
	if r := []rune(name); len(r) > 128 {
		name = string(r[:128])
	}
	var got struct {
		ID int64 `json:"message_thread_id"`
	}
	if err := t.call(ctx, "createForumTopic", map[string]any{"chat_id": number(chat), "name": name}, &got); err != nil {
		return "", err
	}
	if got.ID == 0 {
		return "", errors.New("Telegram made no topic")
	}
	return strconv.FormatInt(got.ID, 10), nil
}

func (t *telegram) Busy(ctx context.Context, chat, thread string) error {
	in := map[string]any{"chat_id": number(chat), "action": "typing"}
	if thread != "" {
		in["message_thread_id"] = number(thread)
	}
	return t.call(ctx, "sendChatAction", in, nil)
}

func (t *telegram) Pressed(ctx context.Context, press, text string) error {
	return t.call(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": press, "text": cut(text, 190)}, nil)
}

func (t *telegram) Commands(ctx context.Context, chat string, all [][2]string) error {
	out := []map[string]string{}
	for _, c := range all {
		out = append(out, map[string]string{"command": c[0], "description": c[1]})
	}
	return t.call(ctx, "setMyCommands", map[string]any{"commands": out, "scope": map[string]any{"type": "chat", "chat_id": number(chat)}}, nil)
}

func units(s string) int { return len(utf16.Encode([]rune(s))) }
