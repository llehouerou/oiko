package automation

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/llehouerou/oiko/bridge"
	"github.com/llehouerou/oiko/internal/home"
)

// A camera's recording Event hands the notify Step the Recording it
// announced; another trigger leaves the Notification without one, and the
// Trace tells why.
func TestANotificationCarriesTheRecordingThatStartedItsRun(t *testing.T) {
	f := fixture()
	f.snap.Devices = append(f.snap.Devices, home.Device{ID: "garden", Name: "Garden", Functions: []home.Function{{Key: "camera", Kind: home.Camera}}})
	var traces []*Trace
	e := New(f, nil, nil, keep(&traces))
	var sent []Notification
	e.NotifyThrough(func(n Notification) { sent = append(sent, n) })
	create(t, e, doc("clips", []string{
		`clip eventTrigger {"target": "device:garden/camera", "capability": "recording", "events": ["person"]}`,
		`btn eventTrigger {"target": "device:switch-alice/button", "capability": "action", "events": ["single"]}`,
		`tell notify {"title": "{name}", "message": "Someone", "video": true}`},
		"clip.out tell.in", "btn.out tell.in"))

	camera := home.TargetDevice("garden", "camera")
	start := time.Date(2026, 10, 1, 8, 30, 0, 0, time.UTC)
	f.emit(e, home.Update{Kind: home.EventOccurred, Ref: &home.Ref{Target: camera, Capability: bridge.RecordingEvent},
		Value: &home.Value{Data: "person", At: start}})
	f.emit(e, home.Update{Kind: home.EventOccurred, Ref: &home.Ref{Target: camera, Capability: bridge.RecordingEvent},
		Value: &home.Value{Data: "motion", At: start}}) // not one it watches
	if len(sent) != 1 || sent[0].Title != "Garden" || sent[0].Recording == nil || *sent[0].Recording != (RecordingAt{camera, start}) {
		t.Fatalf("sent %+v", sent)
	}
	if r := traces[0].Steps[1]; r.Error != "" || r.Notification.Recording == nil {
		t.Errorf("trace %+v", r)
	}

	press(e, f, "switch-alice", "single")
	if len(sent) != 2 || sent[1].Recording != nil || sent[1].Message != "Someone" {
		t.Fatalf("from a button: %+v", sent)
	}
	if r := traces[1].Steps[1]; r.Error == "" {
		t.Errorf("from a button, the trace tells nothing: %+v", r)
	}
}

// remind is an Automation that reminds with a button, whose press sets flag a.
func remind(button string) Document {
	return doc("remind", []string{
		pressSingle,
		`tell notify {"title": "Alarm off", "message": "[{name}]", "button": "` + button + `"}`,
		cmd("on", `"flag:a"`)},
		"single.out tell.in", "tell.pressed on.in")
}

func TestAPressStartsARunFromPressed(t *testing.T) {
	f := fixture()
	var traces []*Trace
	e := New(f, nil, nil, keep(&traces))
	var sent []Notification
	e.NotifyThrough(func(n Notification) { sent = append(sent, n) })
	if e.HasButtons() {
		t.Error("buttons before any Automation")
	}
	d := remind("Activate")
	id := create(t, e, d)
	if s := statusOf(f, id); s.Status != home.AutomationEnabled || !e.HasButtons() {
		t.Fatalf("status %+v, buttons %v", s, e.HasButtons())
	}

	press(e, f, "button-office", "single")
	expect(t, f, "before the press") // then goes on, pressed waits
	n := sent[0]
	if n.Button != "Activate" || n.Automation != id || n.Step != "tell" || len(n.ButtonKey()) == 0 || len(n.ButtonKey()) > 64 {
		t.Fatalf("sent %+v, key %q", n, n.ButtonKey())
	}

	// Not before the clock has started: the home may not be known yet.
	if _, err := e.Press(n.ButtonKey()); !errors.Is(err, home.ErrNotRunning) || !strings.Contains(err.Error(), "starting") {
		t.Errorf("before the start: %v", err)
	}
	expect(t, f, "before the start")
	e.start()

	end, err := e.Press(n.ButtonKey())
	if err != nil {
		t.Fatal(err)
	}
	expect(t, f, "pressed", "flag a map[on:true] 0s")
	if tg := end.Trigger; tg.Step != "tell" || tg.Kind != notify || !tg.Target.IsZero() || tg.By != nil || end.Outcome != home.RunActed {
		t.Errorf("run ended %+v", end)
	}
	if got := path(traces[1]); !slices.Equal(got, []string{"tell [pressed]", "on [then] c1"}) {
		t.Errorf("path %q", got)
	}

	for name, key := range map[string]string{"unknown": "nope", "another Step": buttonKey(id, "on"), "empty": ""} {
		if _, err := e.Press(key); !errors.Is(err, home.ErrNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}

	d.Enabled = false
	if err := e.Replace(id, d); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Press(n.ButtonKey()); !errors.Is(err, home.ErrNotRunning) || e.HasButtons() {
		t.Errorf("disabled: %v, buttons %v", err, e.HasButtons())
	}

	// Broken by a deleted target: still a button to read, so that a press is answered.
	d.Enabled = true
	d.Steps[2] = Step{ID: "on", Kind: command, Params: []byte(`{"targets": ["flag:gone"], "values": {"on": true}}`)}
	if err := e.Replace(id, d); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Press(n.ButtonKey()); !errors.Is(err, home.ErrNotRunning) || !strings.Contains(err.Error(), "broken") {
		t.Errorf("broken: %v", err)
	}

	d = remind("")
	d.Edges = d.Edges[:1]
	if err := e.Replace(id, d); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Press(n.ButtonKey()); !errors.Is(err, home.ErrNotFound) || e.HasButtons() {
		t.Errorf("button removed: %v", err)
	}
	expect(t, f, "while refused")
}

func TestARunawayButtonDoesNotRun(t *testing.T) {
	f := fixture()
	e := New(f, nil, nil, nil)
	e.start()
	id := create(t, e, remind("Activate"))
	var err error
	for range runawayRuns + 1 {
		_, err = e.Press(buttonKey(id, "tell"))
	}
	if !errors.Is(err, home.ErrNotRunning) || statusOf(f, id).Status != home.AutomationRunaway {
		t.Errorf("%v, %+v", err, statusOf(f, id))
	}
}

func TestOnlyAButtonAddsPressed(t *testing.T) {
	f := fixture()
	e := New(f, nil, nil, nil)
	for button, reason := range map[string]string{"": `step "tell" has no output "pressed"`, "  ": "the button's label is blank"} {
		id := create(t, e, remind(button))
		if s := statusOf(f, id); s.Status != home.AutomationBroken || !strings.Contains(s.Reason, reason) {
			t.Errorf("%q: %+v", button, s)
		}
	}
}

func TestAButtonIsUnderstoodAfterARestart(t *testing.T) {
	dir := t.TempDir()
	before := fixture()
	e, err := Open(dir, before, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var sent []Notification
	e.NotifyThrough(func(n Notification) { sent = append(sent, n) })
	id := create(t, e, remind("Activate"))
	press(e, before, "button-office", "single")
	e.Flush()

	f := fixture()
	restarted, err := Open(dir, f, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer restarted.Flush()
	restarted.start()
	end, err := restarted.Press(sent[0].ButtonKey())
	if err != nil || end.Automation != id {
		t.Fatal(end, err)
	}
	expect(t, f, "after a restart", "flag a map[on:true] 0s")
}
