package telegram

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/llehouerou/oiko/internal/automation"
	"github.com/llehouerou/oiko/internal/home"
)

func TestSendPostsToTheChatAndHidesTheToken(t *testing.T) {
	var path, chat, text string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path, chat, text = r.URL.Path, r.FormValue("chat_id"), r.FormValue("text")
	}))
	b := &Bot{api: srv.URL + "/botSECRET", chatID: "42"}
	if err := b.send(context.Background(), automation.Notification{Title: "🚨 Intrusion alert", Message: "Front door"}); err != nil {
		t.Fatal(err)
	}
	if path != "/botSECRET/sendMessage" || chat != "42" || text != "🚨 Intrusion alert\nFront door" {
		t.Errorf("posted %s chat %s: %q", path, chat, text)
	}

	srv.Close()
	err := b.send(context.Background(), automation.Notification{Title: "x"})
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Errorf("unreachable: %v", err)
	}
}

// videos serve the video of every Recording, size bytes long if size is
// set, told by their Content-Length, or else "mp4 of <camera> at <time>";
// unless err.
type videos struct {
	err  error
	size int64
}

var start = time.Date(2026, 10, 1, 8, 30, 0, 0, time.UTC)

func (v videos) Video(_ context.Context, t home.Target, at time.Time) (*http.Response, error) {
	switch {
	case v.err != nil:
		return nil, v.err
	case v.size > 0:
		return &http.Response{StatusCode: http.StatusOK, ContentLength: v.size, Body: io.NopCloser(bytes.NewReader(nil))}, nil
	}
	body := "mp4 of " + t.Key() + " at " + at.Format(time.RFC3339)
	return &http.Response{StatusCode: http.StatusOK, ContentLength: -1, Body: io.NopCloser(strings.NewReader(body))}, nil
}

// telegram records what each method of the Bot API was sent.
func telegram(t *testing.T) (*httptest.Server, map[string]map[string]string) {
	got := map[string]map[string]string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fields := map[string]string{}
		if err := r.ParseMultipartForm(1 << 20); err == nil {
			for k, v := range r.MultipartForm.Value {
				fields[k] = v[0]
			}
			if f, h, err := r.FormFile("video"); err == nil {
				b, _ := io.ReadAll(f)
				fields["video"], fields["filename"] = string(b), h.Filename
			}
		} else {
			r.ParseForm()
			for k, v := range r.PostForm {
				fields[k] = v[0]
			}
		}
		got[r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]] = fields
	}))
	t.Cleanup(srv.Close)
	return srv, got
}

func TestANotificationWithARecordingIsSentAsItsVideo(t *testing.T) {
	srv, got := telegram(t)
	b := &Bot{api: srv.URL + "/botSECRET", chatID: "42", videos: videos{}}
	garden := home.TargetDevice("garden", "camera")
	n := automation.Notification{Title: "Garden", Message: "Someone", Recording: &automation.RecordingAt{Camera: garden, Start: start}}
	if err := b.send(context.Background(), n); err != nil {
		t.Fatal(err)
	}
	v := got["sendVideo"]
	if v["chat_id"] != "42" || v["caption"] != "Garden\nSomeone" || v["video"] != "mp4 of "+garden.Key()+" at 2026-10-01T08:30:00Z" ||
		v["filename"] != "recording.mp4" || got["sendMessage"] != nil {
		t.Errorf("sent %v", got)
	}
}

func TestANotificationWhoseVideoFailsIsSentAsText(t *testing.T) {
	for name, b := range map[string]*Bot{
		"a failing fetch":      {videos: videos{err: errors.New("unreachable")}},
		"no Recordings":        {},
		"over the bot's limit": {videos: videos{size: maxVideo + 1}},
	} {
		srv, got := telegram(t)
		b.api, b.chatID = srv.URL+"/botSECRET", "42"
		n := automation.Notification{Title: "Garden", Recording: &automation.RecordingAt{Camera: home.TargetDevice("garden", "camera"), Start: start}}
		if err := b.send(context.Background(), n); err != nil {
			t.Fatal(err)
		}
		if got["sendVideo"] != nil || got["sendMessage"]["text"] != "Garden\n(its video could not be sent)" {
			t.Errorf("%s: sent %v", name, got)
		}
	}
}

func TestAButtonGoesAsAnInlineKeyboard(t *testing.T) {
	n := automation.Notification{Title: "Alarm off", Button: "Activate", Automation: "remind", Step: "tell"}
	video := n
	video.Recording = &automation.RecordingAt{Camera: home.TargetDevice("garden", "camera"), Start: start}
	want := `{"inline_keyboard":[[{"text":"Activate","callback_data":"` + n.ButtonKey() + `"}]]}`
	for name, c := range map[string]struct {
		videos videos
		n      automation.Notification
		method string
	}{
		"text":                      {videos{}, n, "sendMessage"},
		"video":                     {videos{}, video, "sendVideo"},
		"a video that goes as text": {videos{err: errors.New("unreachable")}, video, "sendMessage"},
	} {
		srv, got := telegram(t)
		b := &Bot{api: srv.URL + "/botSECRET", chatID: "42", videos: c.videos}
		if err := b.send(context.Background(), c.n); err != nil {
			t.Fatal(err)
		}
		if got[c.method]["reply_markup"] != want {
			t.Errorf("%s: sent %v", name, got)
		}
	}

	// A press is only accepted by the chat's number.
	srv, got := telegram(t)
	b := &Bot{api: srv.URL + "/botSECRET", chatID: "@home"}
	if err := b.send(context.Background(), n); err != nil {
		t.Fatal(err)
	}
	if m := got["sendMessage"]; m["reply_markup"] != "" || m["text"] != "Alarm off" {
		t.Errorf("to a named chat: sent %v", got)
	}
}

// botAPI fakes the reading side of the Bot API: getUpdates holds as long
// polling does, and forgets what its offset confirms.
type botAPI struct {
	mu      sync.Mutex
	pending []map[string]any
	calls   []string // every other call, "method key=value…"
	polls   []string // "offset timeout" of each getUpdates
	status  int      // answered to getUpdates if set
	changed chan struct{}
}

func (f *botAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	r.ParseForm()
	f.mu.Lock()
	defer f.mu.Unlock()
	if method != "getUpdates" {
		f.calls = append(f.calls, method+" "+r.PostForm.Encode())
		return
	}
	f.polls = append(f.polls, r.PostForm.Get("offset")+" "+r.PostForm.Get("timeout"))
	if r.PostForm.Get("allowed_updates") != `["callback_query"]` {
		f.status = http.StatusBadRequest
	}
	if f.status != 0 {
		w.WriteHeader(f.status)
		return
	}
	offset, _ := strconv.Atoi(r.PostForm.Get("offset"))
	f.pending = slices.DeleteFunc(f.pending, func(u map[string]any) bool { return u["update_id"].(int) < offset })
	for len(f.pending) == 0 && r.PostForm.Get("timeout") != "0" {
		f.mu.Unlock()
		select {
		case <-f.changed:
			f.mu.Lock()
		case <-r.Context().Done():
			f.mu.Lock()
			return
		}
	}
	json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": f.pending})
}

// push has update id be a press of key on message 7 of chat.
func (f *botAPI) push(id, chat int, key string) {
	f.mu.Lock()
	f.pending = append(f.pending, map[string]any{"update_id": id, "callback_query": map[string]any{
		"id": fmt.Sprint("q", id), "data": key, "message": map[string]any{"message_id": 7, "chat": map[string]any{"id": chat}}}})
	f.mu.Unlock()
	select {
	case f.changed <- struct{}{}:
	default:
	}
}

func (f *botAPI) seen() (calls, polls []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls), slices.Clone(f.polls)
}

// buttons records the presses it is handed; only key "activate" has a Step.
type buttons struct {
	mu      sync.Mutex
	none    bool // no button exists
	pressed []string
}

func (b *buttons) HasButtons() bool { return !b.none }

func (b *buttons) Press(key string) (home.RunEnd, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.pressed = append(b.pressed, key)
	if key != "activate" {
		return home.RunEnd{}, home.ErrNotFound
	}
	return home.RunEnd{Outcome: home.RunActed}, nil
}

func (b *buttons) seen() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.pressed)
}

// listening runs the reading side of a Bot of chat 42 against f until the
// test ends, and returns what it logs.
func listening(t *testing.T, f *botAPI, e *buttons) *logs {
	t.Helper()
	l := &logs{}
	log.SetOutput(l)
	srv := httptest.NewServer(f)
	b := &Bot{api: srv.URL + "/botSECRET", chatID: "42", buttons: e, wait: 20 * time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		b.listen(ctx)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Error("still reading after ctx ended")
		}
		srv.Close()
		log.SetOutput(os.Stderr)
	})
	return l
}

type logs struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *logs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Second); !ok(); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("never ", what)
		}
	}
}

func TestOnlyPressesOfTheConfiguredChatRun(t *testing.T) {
	f, e := &botAPI{changed: make(chan struct{}, 1)}, &buttons{}
	l := listening(t, f, e)
	until(t, "long polling", func() bool { _, p := f.seen(); return len(p) == 2 })
	f.push(10, 43, "activate") // another chat
	until(t, "confirming the other chat's", func() bool { _, p := f.seen(); return slices.Contains(p, "11 50") })
	f.push(11, 42, "gone")
	until(t, "answering the unknown key", func() bool { c, _ := f.seen(); return len(c) == 1 })
	f.push(12, 42, "activate")
	until(t, "confirming the press", func() bool { _, p := f.seen(); return slices.Contains(p, "13 50") })

	if got := e.seen(); !slices.Equal(got, []string{"gone", "activate"}) {
		t.Errorf("pressed %q", got)
	}
	calls, polls := f.seen()
	if polls[0] != "0 0" || polls[1] != "0 50" {
		t.Errorf("polls %q", polls)
	}
	want := []string{
		"answerCallbackQuery callback_query_id=q11&text=Not+run%3A+not+found", // its keyboard stays
		"editMessageReplyMarkup chat_id=42&message_id=7",
		"answerCallbackQuery callback_query_id=q12&text=Done",
	}
	if !slices.Equal(calls, want) {
		t.Errorf("calls %q", calls)
	}
	if s := l.String(); !strings.Contains(s, "ignoring") || strings.Contains(s, "gone") || strings.Contains(s, "activate") {
		t.Errorf("logged %q", s)
	}
}

func TestAPressMadeWhileNotListeningIsNotRun(t *testing.T) {
	f, e := &botAPI{changed: make(chan struct{}, 1)}, &buttons{}
	f.push(5, 42, "activate")
	listening(t, f, e)
	until(t, "long polling", func() bool { _, p := f.seen(); return slices.Contains(p, "6 50") })
	calls, _ := f.seen()
	if len(e.seen()) != 0 || len(calls) != 1 || !strings.Contains(calls[0], "Press+again") {
		t.Errorf("pressed %q, called %q", e.seen(), calls)
	}
}

func TestAConflictBacksOffAndIsLoggedOnce(t *testing.T) {
	f := &botAPI{status: http.StatusConflict}
	l := listening(t, f, &buttons{})
	time.Sleep(300 * time.Millisecond)
	// After 20, 40, 80, then every 120 ms.
	if _, polls := f.seen(); len(polls) < 2 || len(polls) > 6 {
		t.Errorf("%d reads in 300 ms", len(polls))
	}
	if s := l.String(); strings.Count(s, "one reader") != 1 || strings.Contains(s, "SECRET") {
		t.Errorf("logged %q", s)
	}
}

func TestWithoutAButtonNothingIsRead(t *testing.T) {
	f := &botAPI{}
	listening(t, f, &buttons{none: true})
	time.Sleep(100 * time.Millisecond)
	if _, polls := f.seen(); len(polls) != 0 {
		t.Errorf("read %q", polls)
	}
}

func TestReadingNeverTellsTheToken(t *testing.T) {
	gone := httptest.NewServer(nil)
	gone.Close()
	for _, api := range []string{gone.URL + "/botSECRET", "http://x/botSECRET\x7f"} {
		_, err := (&Bot{api: api}).updates(context.Background(), 0, false)
		if err == nil || strings.Contains(err.Error(), "SECRET") {
			t.Errorf("%v", err)
		}
	}
}

func TestAPressIsAnsweredByItsOutcome(t *testing.T) {
	for outcome, c := range map[home.RunOutcome]struct {
		answer  string
		removed bool
	}{
		home.RunActed:   {"Done", true},
		home.RunNothing: {"It ran, but did nothing", false}, // to press again
		home.RunError:   {"It ran, with an error", true},
	} {
		srv, got := telegram(t)
		b := &Bot{api: srv.URL + "/botSECRET", chatID: "42", buttons: ran(outcome)}
		var u update
		if err := json.Unmarshal([]byte(`{"callback_query":{"id":"q","data":"k","message":{"message_id":7,"chat":{"id":42}}}}`), &u); err != nil {
			t.Fatal(err)
		}
		b.press(context.Background(), 42, u, true)
		if answer := got["answerCallbackQuery"]["text"]; answer != c.answer || (got["editMessageReplyMarkup"] != nil) != c.removed {
			t.Errorf("%s: sent %v", outcome, got)
		}
	}
}

// ran is Buttons whose every press ends with this outcome.
type ran home.RunOutcome

func (ran) HasButtons() bool { return true }

func (o ran) Press(string) (home.RunEnd, error) {
	return home.RunEnd{Outcome: home.RunOutcome(o)}, nil
}

// freezing forwards TCP connections to addr. freeze silences those open then,
// neither closing them nor passing anything on, as a router that reconnected
// does; later ones pass.
func freezing(t *testing.T, addr string) (proxy string, freeze func()) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var frozen []*atomic.Bool
	var conns []net.Conn
	go func() {
		for {
			in, err := l.Accept()
			if err != nil {
				return
			}
			out, err := net.Dial("tcp", addr)
			if err != nil {
				in.Close()
				continue
			}
			dead := &atomic.Bool{}
			mu.Lock()
			frozen, conns = append(frozen, dead), append(conns, in, out)
			mu.Unlock()
			pass := func(to, from net.Conn) {
				buf := make([]byte, 32<<10)
				for {
					n, err := from.Read(buf)
					if err != nil {
						to.Close()
						return
					}
					if !dead.Load() {
						to.Write(buf[:n])
					}
				}
			}
			go pass(out, in)
			go pass(in, out)
		}
	}()
	t.Cleanup(func() {
		l.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range conns {
			c.Close()
		}
	})
	return l.Addr().String(), func() {
		mu.Lock()
		defer mu.Unlock()
		for _, dead := range frozen {
			dead.Store(true)
		}
	}
}

// Against a server that speaks HTTP/2, as api.telegram.org does.
func TestASendDoesNotShareThePollsConnection(t *testing.T) {
	type request struct{ conn, proto string }
	seen := make(chan request, 2)
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.Copy(io.Discard, r.Body)
		seen <- request{r.RemoteAddr, r.Proto}
		if strings.HasSuffix(r.URL.Path, "/getUpdates") {
			<-r.Context().Done()
		}
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	t.Cleanup(srv.Close)
	proxy, freeze := freezing(t, srv.Listener.Addr().String()) // cleaned up first

	// The client as it is, but trusting the fake server.
	transport := client.Transport.(*http.Transport).Clone()
	if transport.TLSClientConfig == nil {
		transport.TLSClientConfig = &tls.Config{}
	}
	transport.TLSClientConfig.RootCAs = x509.NewCertPool()
	transport.TLSClientConfig.RootCAs.AddCert(srv.Certificate())
	real := client
	client = &http.Client{Transport: transport}
	t.Cleanup(func() {
		transport.CloseIdleConnections()
		client = real
	})

	b := &Bot{api: "https://" + proxy + "/botSECRET", chatID: "42"}
	ctx, cancel := context.WithCancel(context.Background())
	polled := make(chan struct{})
	go func() {
		b.updates(ctx, 0, true)
		close(polled)
	}()
	defer func() {
		cancel()
		<-polled
	}()
	var poll request
	select {
	case poll = <-seen:
	case <-polled:
		t.Fatal("the poll did not reach the server")
	}
	freeze()
	if err := b.send(context.Background(), automation.Notification{Title: "x"}); err != nil {
		t.Fatal(err)
	}
	if send := <-seen; send.conn == poll.conn || send.proto != "HTTP/1.1" || poll.proto != "HTTP/1.1" {
		t.Errorf("poll %+v, send %+v", poll, send)
	}
}
