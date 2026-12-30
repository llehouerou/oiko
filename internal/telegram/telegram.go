// Package telegram sends Oiko's Notifications to one chat through a Telegram
// bot, with the video of the Recording one carries (ADR 0039), and runs the
// presses of their buttons made in that chat (ADR 0059).
package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/llehouerou/oiko/internal/automation"
	"github.com/llehouerou/oiko/internal/home"
)

// Config is the "telegram" section of Oiko's configuration. Both values are
// read from files, so that they stay out of it.
type Config struct {
	TokenFile  string `json:"tokenFile"`
	ChatIDFile string `json:"chatIdFile"`
}

// Videos is where the video of the Recording a Notification carries is
// found: the home's cameras.
type Videos interface {
	// Video fetches the video of the Recording of camera t that started at.
	Video(ctx context.Context, t home.Target, at time.Time) (*http.Response, error)
}

// Buttons is what the Bot asks about the buttons of Notifications: the engine.
type Buttons interface {
	// HasButtons reports whether an enabled Automation has a button.
	HasButtons() bool
	// Press starts the Run of the button with key.
	Press(key string) (home.RunEnd, error)
}

const (
	sendTimeout  = 10 * time.Second
	videoTimeout = 3 * time.Minute
	// maxVideo is the most a bot may upload (Bot API).
	maxVideo = 50 << 20
	// maxCaption is the longest caption Telegram takes, in characters.
	maxCaption = 1024
	// ponytail: Notifications beyond this many waiting are dropped, logged;
	// a few per day are expected.
	queued = 64
	// pollTimeout is how long Telegram holds a getUpdates with nothing to tell.
	pollTimeout = 50 * time.Second
	// A press read after the Bot had not read for longer than maxDeaf is not
	// run: it may be hours old, and Telegram does not tell when it was made.
	maxDeaf = time.Minute
	// maxUpdates and maxAnswer bound what one getUpdates reads: an update holds
	// the message pressed, of at most a few tens of KB.
	maxUpdates = 10
	maxAnswer  = 1 << 20
	// defaultWait is how often a Bot without buttons looks for one, and how
	// long it first waits after a failed read, doubling up to six times that.
	defaultWait = 5 * time.Second
)

// client speaks HTTP/1.1 only: over HTTP/2 a send would share the long poll's connection, and die with it.
var client = func() *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Protocols = new(http.Protocols)
	t.Protocols.SetHTTP1(true)
	t.TLSClientConfig = nil // Clone copies the default's, which offers HTTP/2
	return &http.Client{Transport: t}
}()

// Bot sends Notifications, one at a time and in order, off the automation
// engine's goroutine. One that fails is logged, never retried; one whose
// video cannot be sent goes as text. While a button exists, it also reads the
// presses of the buttons.
type Bot struct {
	api     string // the Bot API's base URL, with the token
	chatID  string
	videos  Videos
	buttons Buttons
	queue   chan automation.Notification
	wait    time.Duration // defaultWait, but in tests
}

func New(c Config, videos Videos, buttons Buttons) (*Bot, error) {
	token, err := readSecret(c.TokenFile)
	if err != nil {
		return nil, err
	}
	chatID, err := readSecret(c.ChatIDFile)
	if err != nil {
		return nil, err
	}
	return &Bot{api: "https://api.telegram.org/bot" + token, chatID: chatID, videos: videos, buttons: buttons,
		queue: make(chan automation.Notification, queued), wait: defaultWait}, nil
}

func readSecret(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("telegram: %w", err)
	}
	return strings.TrimSpace(string(b)), nil
}

// Notify queues n and returns at once.
func (b *Bot) Notify(n automation.Notification) {
	select {
	case b.queue <- n:
	default:
		log.Printf("telegram: %d notifications waiting, dropping %q", queued, n.Title)
	}
}

// Run sends queued Notifications, and reads the presses of buttons, until ctx
// is cancelled.
func (b *Bot) Run(ctx context.Context) {
	go b.listen(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case n := <-b.queue:
			if err := b.send(ctx, n); err != nil {
				log.Printf("telegram: sending %q: %v", n.Title, err)
			}
		}
	}
}

// send sends n, as the video of its Recording if it carries one and that
// goes through, else as text.
func (b *Bot) send(ctx context.Context, n automation.Notification) error {
	text := strings.TrimSpace(n.Title + "\n" + n.Message)
	keyboard := b.keyboard(n)
	if n.Recording != nil {
		err := b.sendVideo(ctx, *n.Recording, text, keyboard)
		if err == nil {
			return nil
		}
		log.Printf("telegram: the video of %q: %v", n.Title, err)
		text = strings.TrimSpace(text + "\n(its video could not be sent)")
	}
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	form := url.Values{"chat_id": {b.chatID}, "text": {text}}
	if keyboard != "" {
		form.Set("reply_markup", keyboard)
	}
	return b.call(ctx, "sendMessage", form, nil)
}

// chat is the configured chat's numeric id, and false for an "@name": a press
// is only accepted from a chat told apart by its number, which no one else can
// take over.
func (b *Bot) chat() (int64, bool) {
	id, err := strconv.ParseInt(b.chatID, 10, 64)
	return id, err == nil
}

// keyboard is the reply_markup of n's button, or "" if it has none that could
// be pressed.
func (b *Bot) keyboard(n automation.Notification) string {
	if n.Button == "" {
		return ""
	}
	if _, ok := b.chat(); !ok {
		log.Printf("telegram: sending %q without its button: a button needs a numeric chat id", n.Title)
		return ""
	}
	type button struct {
		Text string `json:"text"`
		Data string `json:"callback_data"`
	}
	markup, _ := json.Marshal(map[string]any{"inline_keyboard": [][]button{{{n.Button, n.ButtonKey()}}}})
	return string(markup)
}

// sendVideo uploads the video of Recording r with caption and keyboard as it
// reads it, without keeping it.
func (b *Bot) sendVideo(ctx context.Context, r automation.RecordingAt, caption, keyboard string) error {
	if b.videos == nil {
		return errors.New("no Recordings to read")
	}
	ctx, cancel := context.WithTimeout(ctx, videoTimeout)
	defer cancel()
	video, err := b.videos.Video(ctx, r.Camera, r.Start)
	if err != nil {
		return err
	}
	defer video.Body.Close()
	switch {
	case video.StatusCode != http.StatusOK:
		return fmt.Errorf("its video: %s", video.Status)
	case video.ContentLength > maxVideo:
		return fmt.Errorf("its video is %d MB, over the %d MB a bot may send", video.ContentLength>>20, maxVideo>>20)
	}
	if c := []rune(caption); len(c) > maxCaption {
		caption = string(c[:maxCaption-1]) + "…"
	}
	body, form := io.Pipe()
	w := multipart.NewWriter(form)
	go func() {
		for _, f := range [][2]string{{"chat_id", b.chatID}, {"caption", caption}, {"supports_streaming", "true"}} {
			w.WriteField(f[0], f[1])
		}
		if keyboard != "" {
			w.WriteField("reply_markup", keyboard)
		}
		part, err := w.CreateFormFile("video", "recording.mp4")
		if err == nil {
			var n int64
			if n, err = io.Copy(part, io.LimitReader(video.Body, maxVideo+1)); err == nil && n > maxVideo {
				err = fmt.Errorf("its video is over the %d MB a bot may send", maxVideo>>20)
			}
		}
		if err == nil {
			err = w.Close()
		}
		form.CloseWithError(err)
	}()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.api+"/sendVideo", body)
	if err != nil {
		body.Close()
		return redacted(err)
	}
	req.Header.Set("Content-Type", w.FormDataContentType())
	err = do(req, nil)
	body.Close() // ends the copy if Telegram answered before reading it all
	return err
}

// update is what getUpdates tells, of which only a press of a button counts.
type update struct {
	ID    int64 `json:"update_id"`
	Press *struct {
		ID      string `json:"id"`
		Data    string `json:"data"`
		Message *struct {
			ID   int64 `json:"message_id"`
			Chat struct {
				ID int64 `json:"id"`
			} `json:"chat"`
		} `json:"message"`
	} `json:"callback_query"`
}

// listen reads the presses of buttons by long polling until ctx is cancelled,
// only while a button exists: Telegram lets one program read a bot, and Oiko
// may not be it. Each update is confirmed by the next read's offset.
func (b *Bot) listen(ctx context.Context) {
	var offset int64
	var read time.Time // when updates were last read
	listening := false // whether what is read now was pressed just before
	delay, failure := b.wait, ""
	for ctx.Err() == nil {
		if !b.buttons.HasButtons() {
			pause(ctx, b.wait)
			continue
		}
		chat, ok := b.chat()
		if !ok {
			log.Print("telegram: not reading button presses: a button needs a numeric chat id")
			return
		}
		// What waits after a start, or a long silence, is read at once and not run.
		if time.Since(read) > maxDeaf {
			listening = false
		}
		start := time.Now()
		updates, err := b.updates(ctx, offset, listening)
		if err != nil {
			if ctx.Err() == nil && err.Error() != failure {
				failure = err.Error()
				log.Printf("telegram: reading button presses: %v", err)
			}
			pause(ctx, delay)
			delay = min(2*delay, 6*b.wait)
			continue
		}
		delay, failure = b.wait, ""
		for _, u := range updates {
			offset = u.ID + 1
			b.press(ctx, chat, u, listening)
		}
		read = time.Now()
		if len(updates) == 0 {
			if listening && time.Since(start) < b.wait {
				pause(ctx, b.wait) // a long poll answered at once: don't spin
			}
			listening = true
		}
	}
}

// updates reads the updates from offset on, waiting for one if wait is set.
func (b *Bot) updates(ctx context.Context, offset int64, wait bool) ([]update, error) {
	var timeout time.Duration
	if wait {
		timeout = pollTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout+sendTimeout)
	defer cancel()
	var answer struct {
		Result []update `json:"result"`
	}
	err := b.call(ctx, "getUpdates", url.Values{
		"offset":          {strconv.FormatInt(offset, 10)},
		"timeout":         {strconv.Itoa(int(timeout.Seconds()))},
		"limit":           {strconv.Itoa(maxUpdates)},
		"allowed_updates": {`["callback_query"]`},
	}, &answer)
	return answer.Result, err
}

// press runs u if it is a button pressed in chat while listening, and answers
// it. The button is removed once its Run did something. Anything else is
// ignored.
func (b *Bot) press(ctx context.Context, chat int64, u update, listening bool) {
	p := u.Press
	if p == nil || p.Message == nil || p.Message.Chat.ID != chat {
		log.Print("telegram: ignoring an update that is no button press in the configured chat")
		return
	}
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	answer := "Not run: Oiko was not listening when this was pressed. Press again."
	if !listening {
		log.Print("telegram: not running a button pressed while Oiko was not listening")
	} else if end, err := b.buttons.Press(p.Data); err != nil {
		log.Printf("telegram: a button press did not run: %v", err)
		answer = "Not run: " + err.Error()
	} else {
		answer = "Done"
		switch end.Outcome {
		case home.RunNothing:
			answer = "It ran, but did nothing"
		case home.RunError:
			answer = "It ran, with an error"
		}
		// A Run that did nothing, as one a condition stopped, leaves the button to press again.
		if end.Outcome != home.RunNothing {
			// Before answering, while the phone still holds the button as pressed.
			if err := b.call(ctx, "editMessageReplyMarkup", url.Values{"chat_id": {b.chatID}, "message_id": {strconv.FormatInt(p.Message.ID, 10)}}, nil); err != nil {
				log.Printf("telegram: removing a pressed button: %v", err)
			}
		}
	}
	if err := b.call(ctx, "answerCallbackQuery", url.Values{"callback_query_id": {p.ID}, "text": {answer}}, nil); err != nil {
		log.Printf("telegram: answering a button press: %v", err)
	}
}

// pause waits d, or until ctx is cancelled.
func pause(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// call posts form to method of the Bot API, as do does.
func (b *Bot) call(ctx context.Context, method string, form url.Values, result any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.api+"/"+method, strings.NewReader(form.Encode()))
	if err != nil {
		return redacted(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	return do(req, result)
}

// redacted is err without the URL it was about, which holds the token.
func redacted(err error) error {
	if ue := (*url.Error)(nil); errors.As(err, &ue) {
		return ue.Err
	}
	return err
}

// do sends req to the Bot API, whose answer must be 200, and decodes it into
// result unless that is nil.
func do(req *http.Request, result any) error {
	res, err := client.Do(req)
	if err != nil {
		return redacted(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(res.Body, 200))
		err := fmt.Errorf("%s: %s", res.Status, body)
		if res.StatusCode == http.StatusConflict {
			err = fmt.Errorf("another program reads this bot, or it has a webhook (Telegram allows one reader): %w", err)
		}
		return err
	}
	if result == nil {
		return nil
	}
	return json.NewDecoder(io.LimitReader(res.Body, maxAnswer)).Decode(result)
}
