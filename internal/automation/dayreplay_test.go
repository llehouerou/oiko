package automation

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/llehouerou/oiko/bridge"
	"github.com/llehouerou/oiko/internal/home"
)

func jsonOf(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

// recorded is the History of a replayHome.
type recorded struct {
	r     Recorded
	err   error
	hold  chan struct{} // if set, a read waits for it
	reads atomic.Int32  // asked of it; read it once the engine's are over
}

func (h *recorded) Recorded(map[home.Ref]home.ValueType, time.Time, time.Time) (Recorded, error) {
	h.reads.Add(1)
	if h.hold != nil {
		<-h.hold
	}
	return h.r, h.err
}

// lamp is a Device with a light, or a switch, that can be switched.
func lamp(id home.DeviceID, fn string) home.Device {
	return home.Device{ID: id, Name: string(id), Functions: []home.Function{{Key: fn, Kind: fn,
		Capabilities: []home.Capability{{Key: "state", Type: home.Binary, Access: home.Access{Settable: true}}},
		Roles:        home.Roles{"state": home.RoleControl}}}}
}

// replayHome is a home with three lamps, and its engine reading r, on a fake
// clock at start, with a Holiday Flag enabling a Day replay of targets.
func replayHome(t *testing.T, r *recording, start time.Time, targets ...home.Target) (*fakeHome, *Engine, *clock, string, *[]*Trace) {
	t.Helper()
	f, e, c := timed(start)
	f.snap.Devices = []home.Device{lamp("living", "light"), lamp("bedroom", "light"), lamp("office", "switch"),
		{ID: "porch", Name: "porch", Functions: []home.Function{{Key: "contact", Kind: "contact"}}}}
	e.targets = home.TargetsIn(f.snap)
	e.history, e.rand = &recorded{r: r.Recorded}, rand.New(rand.NewPCG(1, 2))
	var traces []*Trace
	e.record = keep(&traces)
	id := create(t, e, replaying(targets...))
	return f, e, c, id, &traces
}

// replaying is a Day replay of targets, enabled and disabled by the Holiday
// Flag.
func replaying(targets ...home.Target) Document {
	return doc("replayed", []string{
		`holiday-on valueTrigger {"target": "flag:holiday", "capability": "on", "op": "eq", "value": true}`,
		`holiday-off valueTrigger {"target": "flag:holiday", "capability": "on", "op": "eq", "value": false}`,
		fmt.Sprintf(`replay dayReplay {"targets": %s}`, jsonOf(targets))},
		"holiday-on.out replay.enable", "holiday-off.out replay.disable")
}

// read lets the History be read, and the Run that follows happen.
func read(e *Engine, c *clock) {
	e.reads.Wait()
	c.advance(e, c.t)
}

const (
	livingOn   = "living/light map[state:true] 0s"
	livingOff  = "living/light map[state:false] 0s"
	bedroomOn  = "bedroom/light map[state:true] 0s"
	bedroomOff = "bedroom/light map[state:false] 0s"
	officeOn   = "office/switch map[state:true] 0s"
	officeOff  = "office/switch map[state:false] 0s"
)

// week is evenings of the 2nd to the 14th of June: the 8th is the only Monday.
func week() *recording {
	return newRecording().dark(at(2, 3, 0)).evenings(2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14)
}

func replayOf(t *testing.T, e *Engine, id string) ReplayState {
	t.Helper()
	if s := presenceOf(t, e, id, "replay"); s.Replay != nil {
		return *s.Replay
	}
	return ReplayState{}
}

func TestEnablingMidEveningShowsTheDayThenFollowsIt(t *testing.T) {
	f, e, c, id, traces := replayHome(t, week(), at(15, 19, 0), living, bedroom, office)
	holidayStarts(e, f)
	expect(t, f, "before the History is read")
	read(e, c)
	expect(t, f, "enabled at 19:00", livingOn, bedroomOff, officeOn)
	last := (*traces)[len(*traces)-1]
	if last.Trigger.Kind != dayReplay || last.Steps[0].Action != "replaying 2026-06-08" {
		t.Errorf("trace %+v %q", last.Trigger, path(last))
	}
	for _, o := range f.origins {
		if !o.Simulated || o.Step != "replay" {
			t.Errorf("origin %+v", o)
		}
	}
	s := replayOf(t, e, id)
	if s.Day != "2026-06-08" || !s.Until.Equal(at(16, 4, 0)) || !slices.Equal(s.Used, []string{"2026-06-08"}) {
		t.Fatalf("state %+v", s)
	}
	offset := s.Moments[0].At.Sub(at(15, 20, 0))
	if offset < -jitter || offset > jitter {
		t.Errorf("offset %v", offset)
	}
	runs := len(f.runs)
	c.advance(e, at(15, 20, 30))
	expect(t, f, "the office", officeOff)
	c.advance(e, at(15, 23, 59))
	expect(t, f, "the night", bedroomOn, livingOff, bedroomOff)
	if got := len(f.runs) - runs; got != 4 {
		t.Errorf("%d Runs, want one per Moment", got)
	}
	// At 04:00, another day is picked.
	c.advance(e, at(16, 4, 0))
	read(e, c)
	expect(t, f, "the next day", livingOff, bedroomOff, officeOff)
	if s := replayOf(t, e, id); s.Day == "2026-06-08" || len(s.Used) != 2 || !s.Until.Equal(at(17, 4, 0)) {
		t.Errorf("next day: %+v", s)
	}
	c.advance(e, at(16, 19, 0))
	expect(t, f, "its evening", livingOn, officeOn)
}

func TestDisablingLeavesTheLampsAsTheyAre(t *testing.T) {
	f, e, c, id, traces := replayHome(t, week(), at(15, 19, 0), living, bedroom, office)
	holidayStarts(e, f)
	read(e, c)
	f.take()
	set(e, f, home.ValueChanged, holidayRef, false)
	expect(t, f, "disabled")
	if got, want := path((*traces)[len(*traces)-1]), []string{"holiday-off [out]", "replay [] disable"}; !slices.Equal(got, want) {
		t.Errorf("path:\n got  %q\n want %q", got, want)
	}
	if s := presenceOf(t, e, id, "replay"); s.Step != "" {
		t.Errorf("state when disabled: %+v", s)
	}
	c.advance(e, at(17, 23, 0))
	expect(t, f, "later")
}

func TestDisablingWhileTheHistoryIsReadDropsWhatItBrings(t *testing.T) {
	f, e, c, _, _ := replayHome(t, week(), at(15, 19, 0), living)
	h := e.history.(*recorded)
	h.hold = make(chan struct{})
	holidayStarts(e, f)
	set(e, f, home.ValueChanged, holidayRef, false) // not held back by the read
	close(h.hold)
	read(e, c)
	c.advance(e, at(16, 23, 0))
	expect(t, f, "disabled before the read was over")
}

func TestRestartCollapsesWhatCameDue(t *testing.T) {
	f, e, c, id, traces := replayHome(t, week(), at(15, 19, 0), living, bedroom, office)
	holidayStarts(e, f)
	read(e, c)
	f.take()
	before := replayOf(t, e, id)

	// Down from 19:00 to 23:30: the office went off, the bedroom on, the living
	// room off.
	e = restart(t, e, f, c, at(15, 23, 30))
	e.record = keep(traces)
	e.start()
	c.advance(e, c.t)
	expect(t, f, "at startup, the latest of each", officeOff, bedroomOn, livingOff)
	last := (*traces)[len(*traces)-1]
	if !last.Trigger.CatchUp || last.Trigger.Skipped != 2 {
		t.Errorf("trigger %+v, want one catch-up of 3 Moments", last.Trigger)
	}
	if s := replayOf(t, e, id); s.Day != before.Day || len(s.Moments) != 1 || !slices.Equal(s.Used, before.Used) {
		t.Errorf("state after: %+v", s)
	}

	// Down across 04:00: another day, as it is at 19:00.
	e = restart(t, e, f, c, at(16, 19, 0))
	e.record = keep(traces)
	e.start()
	c.advance(e, c.t)
	expect(t, f, "nothing of the day gone by")
	read(e, c)
	expect(t, f, "the new day", livingOn, bedroomOff, officeOn)
	if s := replayOf(t, e, id); s.Day == before.Day || len(s.Used) != 2 {
		t.Errorf("state of the new day: %+v", s)
	}
}

func TestNoEligibleDayDoesNothingAndSaysSo(t *testing.T) {
	f, e, c, id, traces := replayHome(t, newRecording().dark(at(15, 3, 0)), at(15, 19, 0), living)
	holidayStarts(e, f)
	read(e, c)
	expect(t, f, "too little History")
	if got := (*traces)[len(*traces)-1].Steps[0].Action; got != "no past day to replay" {
		t.Errorf("action %q", got)
	}
	if s := replayOf(t, e, id); s.Day != "" || !s.Until.Equal(at(16, 4, 0)) {
		t.Errorf("state %+v", s)
	}
	// It tries again the next day.
	e.history.(*recorded).r = week().Recorded
	c.advance(e, at(16, 4, 0))
	read(e, c)
	expect(t, f, "the next day", livingOff)
}

func TestRefusedAndUnswitchableTargetsAreInTheTrace(t *testing.T) {
	porch := home.TargetDevice("porch", "contact")
	f, e, c, _, traces := replayHome(t, week(), at(15, 19, 0), living, porch, office)
	f.refuse = map[home.Target]bool{living: true}
	holidayStarts(e, f)
	read(e, c)
	expect(t, f, "the others", officeOn)
	r := (*traces)[len(*traces)-1].Steps[0]
	if r.Error != "no on/off to switch: porch" || len(r.Commands) != 2 || r.Commands[0].Refused == "" {
		t.Errorf("reached %+v", r)
	}
}

func TestADayReplayOfAnUnknownTargetIsBroken(t *testing.T) {
	f, e, _, id, _ := replayHome(t, week(), at(15, 19, 0), living, home.TargetDevice("gone", "light"))
	if s := statusOf(f, id); s.Status != home.AutomationBroken || s.Step != "replay" {
		t.Errorf("status %+v", s)
	}
	holidayStarts(e, f)
	expect(t, f, "broken")
}

// A Detached Device keeps its Functions: its Commands are Home's business.
func TestADetachedDeviceIsStillReplayed(t *testing.T) {
	f, e, c, id, _ := replayHome(t, week(), at(15, 19, 0), living, office)
	d := lamp("living", "light")
	d.Detached = true
	f.emit(e, home.Update{Kind: home.DevicesChanged, Devices: []home.Device{d, f.snap.Devices[1], f.snap.Devices[2]}})
	if s := statusOf(f, id); s.Status != home.AutomationEnabled {
		t.Fatalf("status %+v", s)
	}
	holidayStarts(e, f)
	read(e, c)
	expect(t, f, "detached", livingOn, officeOn)
}

func TestADayReplayTakesDeviceFunctionsOnly(t *testing.T) {
	for _, params := range []string{`{}`, `{"targets": []}`, `{"targets": ["aggregate:veranda"]}`, `{"targets": ["flag:a"]}`, `{"targets": ["device:a"]}`} {
		var s step
		if err := kinds[dayReplay].parse(&s, json.RawMessage(params), nil); err == nil {
			t.Errorf("%s: accepted", params)
		}
	}
}

// Lamps switching one after another, each just too far from the last to share
// its Run, stay within the runaway guard.
func TestABusyDayDoesNotRunAway(t *testing.T) {
	r := newRecording().dark(at(8, 3, 0))
	lamps := []home.Target{living, bedroom, office}
	for i := range 90 {
		from := at(8, 20, 0).Add(time.Duration(i) * (together + time.Millisecond))
		l := lamps[i%3]
		r.set(l, "state", from.Add(time.Duration(i/3)*5*time.Minute), i/3%2 == 0)
	}
	for i := range 60 {
		r.set(living, "brightness", at(8, 20, 0).Add(time.Duration(i)*time.Millisecond*100), float64(i))
	}
	f, e, c, id, _ := replayHome(t, r, at(15, 19, 0), lamps...)
	holidayStarts(e, f)
	read(e, c)
	moments := replayOf(t, e, id).Moments
	for i := 1; i < len(moments); i++ {
		if d := moments[i].At.Sub(moments[i-1].At); d <= together {
			t.Fatalf("moments %v apart", d)
		}
	}
	c.advance(e, at(16, 3, 0))
	if s := statusOf(f, id); s.Status != home.AutomationEnabled || len(f.runs) < len(moments) {
		t.Errorf("status %+v after %d Runs of %d Moments", s, len(f.runs), len(moments))
	}
}

// The Commands a presence simulation's Runs issue are told as a simulation's,
// through the Steps between, but not those of a Run a Timer starts later.
func TestCommandsOfAPresenceSimulationAreSimulated(t *testing.T) {
	f, e, c := timed(at(15, 12, 0))
	create(t, e, doc("simulated", []string{
		`holiday-on valueTrigger {"target": "flag:holiday", "capability": "on", "op": "eq", "value": true}`,
		`sim presenceSimulation {"from": "18:00", "to": "21:00", "minBlocks": 1, "maxBlocks": 1, "minDuration": 1800, "maxDuration": 1800}`,
		`relay code {"source": "def run(trigger, state):\n    command(\"b\", on = True)\n    return \"then\"\n", "bindings": {"b": "flag:b"}, "outputs": ["then"]}`,
		`after command {"targets": ["flag:a"], "values": {"on": true}}`,
		`later timer {"duration": 1, "reentry": "keep"}`,
		`late command {"targets": ["flag:a2"], "values": {"on": true}}`,
		cmd("plain", `"flag:night"`),
		`press eventTrigger {"target": "device:button-office/button", "capability": "action", "events": ["single"]}`},
		"holiday-on.out sim.enable", "sim.on relay.run", "sim.on later.start", "relay.then after.in", "later.fired late.in", "press.out plain.in"))
	holidayStarts(e, f)
	c.advance(e, at(15, 21, 0))
	var got []string
	for i, cmd := range f.take() {
		got = append(got, fmt.Sprint(strings.Fields(cmd)[1], " ", f.origins[i].Simulated))
	}
	if want := []string{"b true", "a true", "a2 false"}; !slices.Equal(got, want) {
		t.Errorf("simulated: %q, want %q", got, want)
	}
	f.origins = nil
	press(e, f, "button-office", "single") // the next Run starts clean
	if len(f.origins) != 1 || f.origins[0].Simulated {
		t.Errorf("origins %+v", f.origins)
	}
}

// logged keeps what is logged until the test ends, and counts the lines about
// a Day replay.
func logged(t *testing.T) func() int {
	var b bytes.Buffer
	log.SetOutput(&b)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return func() int { return strings.Count(b.String(), "day replay: ") }
}

// enablingEvening is what 19:00 of an evening of week() shows.
var enablingEvening = []string{livingOn, bedroomOff, officeOn}

func TestAFailedReadIsTriedAgainUntilItAnswers(t *testing.T) {
	lines := logged(t)
	f, e, c, id, traces := replayHome(t, week(), at(15, 19, 0), living, bedroom, office)
	h := e.history.(*recorded)
	h.err = errors.New("disk on fire")
	holidayStarts(e, f)
	read(e, c)
	expect(t, f, "failed")
	last := (*traces)[len(*traces)-1]
	if last.Outcome != home.RunError || last.Steps[0].Error != "reading the History: disk on fire" {
		t.Errorf("%s %+v", last.Outcome, last.Steps[0])
	}
	if s := replayOf(t, e, id); s.Why != unreadable || s.Day != "" {
		t.Errorf("state %+v", s)
	}
	runs := len(f.runs)
	c.advance(e, at(15, 19, 5))
	read(e, c)
	if h.reads.Load() != 2 || len(f.runs) != runs || lines() != 1 {
		t.Errorf("failing again: %d reads, %d new Runs, %d log lines", h.reads.Load(), len(f.runs)-runs, lines())
	}
	h.err = nil
	c.advance(e, at(15, 19, 10))
	read(e, c)
	expect(t, f, "read at last", enablingEvening...)
	if s := replayOf(t, e, id); s.Why != "" || s.Day == "" {
		t.Errorf("state %+v", s)
	}
}

func TestAFailedReadIsTriedAgainAfterARestart(t *testing.T) {
	lines := logged(t)
	f, e, c, id, traces := replayHome(t, week(), at(15, 19, 0), living, bedroom, office)
	h := e.history.(*recorded)
	h.err = errors.New("disk on fire")
	holidayStarts(e, f)
	read(e, c)

	e = restart(t, e, f, c, at(15, 19, 30))
	e.record = keep(traces)
	e.start()
	read(e, c)
	if s := replayOf(t, e, id); s.Why != unreadable || lines() != 1 {
		t.Errorf("after the restart: %+v, %d log lines", s, lines())
	}
	h.err = nil
	c.advance(e, at(15, 19, 35))
	read(e, c)
	expect(t, f, "read at last", enablingEvening...)
}

func TestALateReadIsNeverDoubled(t *testing.T) {
	lines := logged(t)
	f, e, c, id, _ := replayHome(t, week(), at(15, 19, 0), living, bedroom, office)
	h := e.history.(*recorded)
	h.hold = make(chan struct{})
	holidayStarts(e, f)
	c.advance(e, at(15, 19, 20))
	expect(t, f, "no answer")
	if s := replayOf(t, e, id); s.Why != unanswered || lines() != 1 {
		t.Errorf("late: %+v, %d log lines", s, lines())
	}
	close(h.hold)
	read(e, c)
	expect(t, f, "answered late", enablingEvening...)
	if n := h.reads.Load(); n != 1 {
		t.Errorf("%d reads, want the one", n)
	}
}

// A read still running at 04:00 was for the day gone by: another follows it.
func TestAReadHungOverNightIsReplacedOnceItAnswers(t *testing.T) {
	f, e, c, id, _ := replayHome(t, week(), at(15, 19, 0), living, bedroom, office)
	h := e.history.(*recorded)
	h.hold = make(chan struct{})
	holidayStarts(e, f)
	c.advance(e, at(16, 4, 30))
	expect(t, f, "no answer")
	close(h.hold)
	read(e, c)
	expect(t, f, "the new day", livingOff, bedroomOff, officeOff)
	if s := replayOf(t, e, id); h.reads.Load() != 2 || !s.Until.Equal(at(17, 4, 0)) {
		t.Errorf("%d reads, state %+v", h.reads.Load(), s)
	}
}

func TestAnEditWhileAReadIsUnderWayReadsAgainAfterIt(t *testing.T) {
	f, e, c, id, _ := replayHome(t, week(), at(15, 19, 0), living, bedroom, office)
	h := e.history.(*recorded)
	h.hold = make(chan struct{})
	holidayStarts(e, f)
	if err := e.Replace(id, replaying(living)); err != nil {
		t.Fatal(err)
	}
	close(h.hold)
	read(e, c)
	expect(t, f, "the edited targets only", livingOn)
	if n := h.reads.Load(); n != 2 {
		t.Errorf("%d reads", n)
	}
}

func TestDisablingAndEnablingAgainWhileAReadIsUnderWay(t *testing.T) {
	f, e, c, _, _ := replayHome(t, week(), at(15, 19, 0), living, bedroom, office)
	h := e.history.(*recorded)
	h.hold = make(chan struct{})
	holidayStarts(e, f)
	set(e, f, home.ValueChanged, holidayRef, false)
	set(e, f, home.ValueChanged, holidayRef, true)
	close(h.hold)
	read(e, c)
	expect(t, f, "enabled again", enablingEvening...)
	if n := h.reads.Load(); n != 2 {
		t.Errorf("%d reads", n)
	}
}

func TestARestartWhileAReadIsUnderWayReadsAgain(t *testing.T) {
	f, e, c, _, _ := replayHome(t, week(), at(15, 19, 0), living, bedroom, office)
	h := e.history.(*recorded)
	h.hold = make(chan struct{})
	holidayStarts(e, f)
	old := e
	e = restart(t, e, f, c, at(15, 19, 1))
	e.start()
	close(h.hold)
	old.reads.Wait()
	read(e, c)
	expect(t, f, "after the restart", enablingEvening...)
}

func TestASecondEnableChangesNothing(t *testing.T) {
	f, e, c := timed(at(15, 19, 0))
	f.snap.Devices = []home.Device{lamp("living", "light")}
	e.targets = home.TargetsIn(f.snap)
	h := &recorded{r: week().Recorded, hold: make(chan struct{})}
	e.history = h
	id := create(t, e, doc("asked", []string{`go manualTrigger {}`,
		fmt.Sprintf(`replay dayReplay {"targets": %s}`, jsonOf([]home.Target{living}))}, "go.out replay.enable"))
	enable := func() {
		if _, err := e.Trigger(id, "go", home.Origin{}); err != nil {
			t.Fatal(err)
		}
	}
	enable()
	enable() // while reading
	close(h.hold)
	read(e, c)
	expect(t, f, "enabled", livingOn)
	before := replayOf(t, e, id)
	enable()
	read(e, c)
	expect(t, f, "enabled again")
	if s := replayOf(t, e, id); h.reads.Load() != 1 || jsonOf(s) != jsonOf(before) {
		t.Errorf("%d reads, state %+v, was %+v", h.reads.Load(), s, before)
	}
}

// Against a real Home, which refuses a whole Command for one value: the lamp is
// still switched.
func TestARefusedBrightnessOrColourStillSwitchesTheLamp(t *testing.T) {
	low, high, top := 250.0, 454.0, 254.0
	settable := home.Access{Observable: true, Settable: true}
	state := home.Capability{Key: "state", Type: home.Binary, Access: settable, Category: home.Primary}
	brightness := home.Capability{Key: "brightness", Type: home.Numeric, Access: settable, Category: home.Primary, Max: &top}
	temp := home.Capability{Key: "color_temp", Type: home.Numeric, Access: settable, Category: home.Primary, Min: &low, Max: &high}
	observed := home.Capability{Key: "brightness", Type: home.Numeric, Access: home.Access{Observable: true}, Category: home.Primary}
	for _, x := range []struct {
		name, capability string
		value            float64
		has              []home.Capability
		offline          bool
		refusal          string
	}{
		{"not settable", "brightness", 100, []home.Capability{state, observed}, false, "brightness is not settable"},
		{"brightness out of range", "brightness", 255, []home.Capability{state, brightness}, false, "brightness out of range"},
		{"colour temperature out of range", "color_temp", 153, []home.Capability{state, brightness, temp}, false, "color_temp out of range"},
		{"Capability gone", "brightness", 100, []home.Capability{state}, false, "not found"},
		{"the on/off refused too", "brightness", 100, []home.Capability{state, brightness}, true, "bridge offline"},
	} {
		h := home.New(nil)
		z := h.Attach("zigbee2mqtt", nopBridge{})
		z.SetOnline(true)
		z.Replayed()
		z.SyncDevices([]bridge.Device{{NativeAddress: "0xlamp", Functions: []bridge.Function{{Key: "light", Kind: "light", Capabilities: x.has}}}})
		z.SetOnline(!x.offline)
		snap, _, cancel := h.Subscribe()
		cancel()
		target := home.TargetDevice(snap.Devices[0].ID, "light")
		r := newRecording().set(target, "state", at(8, 3, 0), false).set(target, x.capability, at(8, 3, 0), x.value)
		r.lit(target, at(8, 18, 0), at(8, 23, 0))

		var traces []*Trace
		e := New(h, nil, nil, keep(&traces))
		c := &clock{at(15, 19, 0)}
		e.now = func() time.Time { return c.t }
		e.history = &recorded{r: r.Recorded}
		id := create(t, e, doc("real", []string{`go manualTrigger {}`,
			fmt.Sprintf(`replay dayReplay {"targets": ["%s"]}`, target)}, "go.out replay.enable"))
		if _, err := e.Trigger(id, "go", home.Origin{}); err != nil {
			t.Fatal(err)
		}
		read(e, c)

		got := traces[len(traces)-1].Steps[0].Commands
		if len(got) != 2 || !strings.Contains(got[0].Refused, x.refusal) || got[0].Values[x.capability] != x.value {
			t.Errorf("%s: %+v", x.name, got)
			continue
		}
		if again := got[1]; jsonOf(again.Values) != `{"state":true}` || (again.Refused != "") != x.offline {
			t.Errorf("%s: tried again %+v", x.name, again)
		}
	}
}
