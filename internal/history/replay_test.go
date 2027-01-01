package history

import (
	"reflect"
	"testing"
	"time"

	"github.com/llehouerou/oiko/internal/automation"
	"github.com/llehouerou/oiko/internal/home"
)

func TestRecordedReadsWhatADayReplayIsMadeOf(t *testing.T) {
	s := open(t)
	hue := Series{Ref: lamp.Ref("color_hs"), Type: home.Composite}
	record(s, state, false, -time.Hour)
	record(s, state, true, time.Hour)
	record(s, state, false, 3*time.Hour)
	record(s, hue, map[string]any{"hue": 30.0, "saturation": 80.0}, time.Hour)
	s.Follow(home.Update{Kind: home.AvailabilityChanged, Target: home.TargetDevice("lamp", ""), Availability: home.Offline})
	s.Command(command("person", home.Pending, at(time.Hour), home.Origin{Person: "alice"}))
	s.Command(command("plain", home.Pending, at(time.Hour), home.Origin{Automation: "a", Step: "s"}))
	s.Command(command("simulated", home.Pending, at(2*time.Hour), home.Origin{Automation: "a", Step: "s", Simulated: true}))
	s.Command(command("later", home.Pending, at(9*time.Hour), home.Origin{Automation: "a", Step: "s", Simulated: true}))
	written(s)
	addGap(t, s, time.Hour, 2*time.Hour, 0)

	offline := lamp.Ref("") // its Device's Availability
	r, err := s.Recorded(map[home.Ref]home.ValueType{state.Ref: state.Type, hue.Ref: hue.Type, offline: home.Enum, brightness.Ref: brightness.Type},
		at(0), time.Now().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	data := func(ref home.Ref) (all []any) {
		for _, p := range r.Series[ref] {
			all = append(all, p.Data)
		}
		return all
	}
	same(t, "state, from the one in force", data(state.Ref), []any{false, true, false})
	same(t, "colour", data(hue.Ref), []any{map[string]any{"hue": 30.0, "saturation": 80.0}})
	same(t, "availability", data(offline), []any{"offline"})
	same(t, "nothing recorded", data(brightness.Ref), []any(nil))
	if !r.Series[state.Ref][1].At.Equal(at(time.Hour)) {
		t.Errorf("at %v", r.Series[state.Ref][1].At)
	}
	if want := []automation.Span{{From: time.Unix(0, at(time.Hour).UnixNano()), To: time.Unix(0, at(2*time.Hour).UnixNano())}}; !reflect.DeepEqual(r.Gaps, want) {
		t.Errorf("gaps %v", r.Gaps)
	}
	if len(r.Simulated) != 2 || !r.Simulated[0].Equal(at(2*time.Hour)) {
		t.Errorf("simulated %v", r.Simulated)
	}
}

// From a presence simulation to the History, through a real Home: the Command
// a Step downstream of it issues is read back as simulated.
func TestACommandOfAPresenceSimulationReachesTheHistoryAsSimulated(t *testing.T) {
	s := open(t)
	h, err := home.Open(t.TempDir(), s.Command)
	if err != nil {
		t.Fatal(err)
	}
	flag, err := h.CreateFlag("Holiday lamp")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	lamp := home.TargetFlag(flag).Key()
	e := automation.New(h, nil, nil, s.Record)
	// Enabled then disabled within its window, it turns the lamp off.
	id, err := e.Create(automation.Document{Name: "simulated", Enabled: true,
		Steps: []automation.Step{
			{ID: "start", Kind: "manualTrigger", Params: []byte(`{}`)},
			{ID: "stop", Kind: "manualTrigger", Params: []byte(`{}`)},
			{ID: "sim", Kind: "presenceSimulation", Params: []byte(`{"from": "` + now.Add(-time.Hour).Format("15:04") + `", "to": "` + now.Add(time.Hour).Format("15:04") +
				`", "minBlocks": 1, "maxBlocks": 1, "minDuration": 60, "maxDuration": 60}`)},
			{ID: "off", Kind: "command", Params: []byte(`{"targets": ["` + lamp + `"], "values": {"on": false}}`)},
		},
		Edges: []automation.Edge{
			{From: automation.Port{Step: "start", Handle: "out"}, To: automation.Port{Step: "sim", Handle: "enable"}},
			{From: automation.Port{Step: "stop", Handle: "out"}, To: automation.Port{Step: "sim", Handle: "disable"}},
			{From: automation.Port{Step: "sim", Handle: "off"}, To: automation.Port{Step: "off", Handle: "in"}},
		}})
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range []string{"start", "stop"} {
		if _, err := e.Trigger(id, step, home.Origin{}); err != nil {
			t.Fatal(err)
		}
	}
	written(s)
	r, err := s.Recorded(nil, now.Add(-time.Minute), time.Now().Add(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Simulated) != 1 {
		t.Errorf("simulated %v", r.Simulated)
	}
}
