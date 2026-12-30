package automation

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/llehouerou/oiko/bridge"
	"github.com/llehouerou/oiko/internal/home"
)

// Notification is a message an Automation sends the home's Telegram chat,
// never a Person, with the video of a Recording when it carries one, and a
// button when its Step has one (ADR 0059).
type Notification struct {
	Title     string       `json:"title"`
	Message   string       `json:"message"`
	Recording *RecordingAt `json:"recording,omitempty"`
	Button    string       `json:"button,omitempty"` // its button's label
	// The Automation and the Step it comes from, which its button runs.
	Automation string `json:"-"`
	Step       string `json:"-"`
}

// ButtonKey is what Engine.Press finds n's button by.
func (n Notification) ButtonKey() string { return buttonKey(n.Automation, n.Step) }

// buttonKey is derived, so that a press is understood after a restart without
// any stored state; Telegram takes at most 64 bytes of it.
func buttonKey(automation, step string) string {
	sum := sha256.Sum256([]byte(automation + "\x00" + step))
	return base64.RawURLEncoding.EncodeToString(sum[:16])
}

// RecordingAt is the Recording of camera Function Camera that started at
// Start, as the Event announcing it tells (ADR 0039).
type RecordingAt struct {
	Camera home.Target `json:"camera"`
	Start  time.Time   `json:"start"`
}

// notifyStep sends a Notification, then goes on whether or not it could.
// "{name}" in it reads the Name of the Target that started the Run; with
// video, it carries the Recording whose Event started the Run. With a button,
// pressing it starts a Run from pressed, through Engine.Press.
// Params: {title, message, video, button}. Handles: in → then, and pressed
// with a button.
type notifyStep struct{ p notifyParams }

type notifyParams struct {
	Title   string `json:"title"`
	Message string `json:"message"`
	Video   bool   `json:"video,omitempty"`
	Button  string `json:"button,omitempty"`
}

func parseNotify(s *step, p notifyParams, _ *Place) error {
	if strings.TrimSpace(p.Title+p.Message) == "" {
		return errors.New("a title or a message is required")
	}
	s.outputs = []string{"then"}
	if p.Button != "" {
		if p.Button = strings.TrimSpace(p.Button); p.Button == "" {
			return errors.New("the button's label is blank")
		}
		s.outputs = append(s.outputs, "pressed")
	}
	s.kind = &notifyStep{p}
	return nil
}

func (s *notifyStep) reached(x visit, _ int) {
	trigger := x.e.trace.Trigger
	name := x.e.targets.Name(trigger.Target)
	n := Notification{Title: strings.ReplaceAll(s.p.Title, "{name}", name), Message: strings.ReplaceAll(s.p.Message, "{name}", name)}
	if s.p.Button != "" {
		n.Button, n.Automation, n.Step = s.p.Button, x.a.doc.ID, x.a.doc.Steps[x.i].ID
	}
	r := x.record()
	if s.p.Video {
		if f, ok := x.e.targets.Function(trigger.Target); ok && f.Kind == home.Camera && trigger.Capability == bridge.RecordingEvent {
			n.Recording = &RecordingAt{trigger.Target, trigger.Time}
		} else {
			r.Error = "no video: the Run did not start from a camera's recording Event"
		}
	}
	r.Notification = &n
	if x.e.notify == nil {
		r.Error = "notifications are not configured"
	} else {
		x.e.notify(n)
	}
	x.fire(0)
}

// NotifyThrough has Notifications handed to send, which must return at once.
// Without it, a notify Step fails. Call it before Run.
func (e *Engine) NotifyThrough(send func(Notification)) { e.notify = send }

// buttonOf is the label of the button of s, or "" unless it is a notify Step
// with one. It reads the Document, as a broken Automation may not compile.
func buttonOf(s Step) string {
	var p notifyParams
	if s.Kind != notify || json.Unmarshal(s.Params, &p) != nil {
		return ""
	}
	return strings.TrimSpace(p.Button)
}

// HasButtons reports whether an enabled Automation has a button to press.
func (e *Engine) HasButtons() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.ContainsFunc(e.autos, func(a *automation) bool {
		return a.doc.Enabled && slices.ContainsFunc(a.doc.Steps, func(s Step) bool { return buttonOf(s) != "" })
	})
}

// Press starts a Run from the pressed output of the notify Step whose button
// has key, at once, and returns how it ended. As with Trigger, only an enabled
// Automation, neither broken nor runaway, runs, and none before the clock has
// started: until the home is known, a condition would read no Value. Nobody is
// named as having started it: a Telegram chat is no Person.
func (e *Engine) Press(key string) (home.RunEnd, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.started.IsZero() {
		return home.RunEnd{}, fmt.Errorf("%w: Oiko is starting", home.ErrNotRunning)
	}
	for _, a := range e.autos {
		for i, s := range a.doc.Steps {
			if buttonOf(s) != "" && buttonKey(a.doc.ID, s.ID) == key {
				// "pressed" is the second output, which only a compiled Step has.
				return e.runAsked(a, i, 1, home.Trigger{Time: e.now()})
			}
		}
	}
	return home.RunEnd{}, fmt.Errorf("%w: no Step has this button any more", home.ErrNotFound)
}
