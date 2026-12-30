package home

import (
	"testing"
	"time"

	"github.com/llehouerou/oiko/bridge"
)

// valueOf is the Value of Capability key of Aggregate id, nil data for none.
func valueOf(h *Home, id AggregateID, key string) Value {
	v, _ := value(h, TargetAggregate(id).Ref(key))
	return v
}

func TestAnAggregateIgnoresMembersLastReportedOffline(t *testing.T) {
	h, updates, _ := aggregates(t)
	port(h).SetOnline(true)
	port(h).Replayed()
	ms := members(t, h, "0xm1", "0xm2")
	anyID, _ := h.CreateAggregate("Any", ms, Any, "")
	allID, _ := h.CreateAggregate("All", ms, All, "")
	nestedID, _ := h.CreateAggregate("Nested", []Target{TargetAggregate(anyID)}, Any, "")
	area, err := h.CreateArea("Veranda", "")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range ms {
		if err := h.SetArea(TargetDevice(m.Device(), ""), area); err != nil {
			t.Fatal(err)
		}
	}
	areaID := areaAggregateID(area, "occupancy")
	check := func(step string, wantAny, wantAll bool) {
		t.Helper()
		for id, want := range map[AggregateID]bool{anyID: wantAny, allID: wantAll, nestedID: wantAny, areaID: wantAny} {
			if got := valueOf(h, id, "occupancy").Data; got != want {
				t.Errorf("%s: %s = %v, want %v", step, id, got, want)
			}
		}
	}
	long := time.Now().Add(-time.Hour)
	port(h).Report("0xm1", []bridge.Reading{{Function: "occupancy", Capability: "occupancy", Data: true}}, long)
	port(h).Report("0xm2", []bridge.Reading{{Function: "occupancy", Capability: "occupancy", Data: false}}, long)
	check("both heard", true, false)

	drain(updates)
	before := time.Now()
	port(h).SetAvailability("0xm1", Offline)
	check("m1 offline", false, false)
	for _, u := range aggregateValues(drain(updates)) {
		if u.Initial {
			t.Errorf("%s announced as replayed state", *u.Ref)
		}
	}
	// The Aggregate took false now, not when m2 did: a refresh of m2 does not take it back.
	occupied(h, "0xm2", false)
	if v := valueOf(h, anyID, "occupancy"); v.Since.Before(before) {
		t.Errorf("any clear since %v, want since m1 dropped out", v.Since)
	}
	if v, _ := value(h, ms[0].Ref("occupancy")); v.Data != true {
		t.Errorf("m1's own Value = %v, want its last one", v.Data)
	}

	drain(updates)
	port(h).SetOnline(false) // unknown, but m1 was last reported offline
	check("Bridge offline", false, false)
	port(h).SetOnline(true)
	check("Bridge back", false, false)
	for _, u := range aggregateValues(drain(updates)) {
		if u.Kind == ValueChanged {
			t.Errorf("the outage changed %s", *u.Ref)
		}
	}

	port(h).SetAvailability("0xm1", Online)
	check("m1 back", true, false)

	port(h).SetOnline(false)
	port(h).SetAvailability("0xm1", Offline) // reported during the outage: it counts at once
	check("m1 offline during an outage", false, false)
	port(h).SetOnline(true)

	port(h).SetAvailability("0xm1", Online)
	port(h).SetAvailability("0xm1", Unknown)
	check("m1 unknown", true, false)

	occupied(h, "0xm2", true)
	port(h).SetAvailability("0xm1", Offline)
	since := valueOf(h, anyID, "occupancy").Since
	port(h).SetAvailability("0xm2", Offline)
	check("all offline", true, true)
	if v := valueOf(h, anyID, "occupancy"); !v.Since.Equal(since) {
		t.Errorf("all offline: since %v, want the kept %v", v.Since, since)
	}
	occupied(h, "0xm2", false) // nor does a report from an offline member count
	check("all offline, one reporting", true, true)
	if av := snapshot(h).Availability[TargetAggregate(anyID)]; av != Offline {
		t.Errorf("availability = %q, want offline", av)
	}
}

func TestAnOfflineMemberLeavesNumericValuesButNotCounters(t *testing.T) {
	energy := Capability{Key: "energy", Type: Numeric, Counter: true}
	power := Capability{Key: "power", Type: Numeric}
	h, _, _ := aggregates(t)
	port(h).SyncDevices([]bridge.Device{motion("0xm1", energy, power), motion("0xm2", energy, power)})
	sum, _ := h.CreateAggregate("Veranda", members(t, h, "0xm1", "0xm2"), "", Sum)
	mean, _ := h.CreateAggregate("Veranda mean", members(t, h, "0xm1", "0xm2"), "", Mean)
	for address, v := range map[string]float64{"0xm1": 10, "0xm2": 20} {
		port(h).Report(address, []bridge.Reading{{Function: "occupancy", Capability: "energy", Data: v}, {Function: "occupancy", Capability: "power", Data: v}}, time.Now())
	}
	port(h).SetAvailability("0xm1", Offline)
	for key, want := range map[string]float64{"energy": 30, "power": 20} {
		if got := valueOf(h, sum, key).Data; got != want {
			t.Errorf("%s = %v, want %v", key, got, want)
		}
	}
	if got := valueOf(h, mean, "power").Data; got != 20.0 {
		t.Errorf("mean power = %v, want 20", got)
	}
}

func TestABrightnessIgnoresAnOfflineLightLeftOn(t *testing.T) {
	h, _, _ := aggregates(t)
	b2 := bulb
	b2.NativeAddress, b2.Name = "0xb2", "0xb2"
	port(h).SyncDevices([]bridge.Device{bulb, b2})
	ms := []Target{TargetDevice(idOf(t, h, "0xbulb"), "light"), TargetDevice(idOf(t, h, "0xb2"), "light")}
	id, _ := h.CreateAggregate("Bedroom", ms, "", "")
	for address, v := range map[string]float64{"0xbulb": 254, "0xb2": 4} {
		port(h).Report(address, []bridge.Reading{
			{Function: "light", Capability: "state", Data: address == "0xbulb"},
			{Function: "light", Capability: "brightness", Data: v},
		}, time.Now())
	}
	port(h).SetAvailability("0xbulb", Offline) // cut at the wall, last on
	if state, bri := valueOf(h, id, "state").Data, valueOf(h, id, "brightness").Data; state != false || bri != 4.0 {
		t.Errorf("state %v brightness %v, want false and 4", state, bri)
	}
}

// Retained Values may replay before the retained Availability that drops one.
func TestAMemberReplayedOfflineIsReplayedState(t *testing.T) {
	h, updates, _ := aggregates(t) // its Bridge not replayed yet
	port(h).SetOnline(true)
	id, _ := h.CreateAggregate("Any", members(t, h, "0xm1", "0xm2"), Any, "")
	drain(updates)
	occupied(h, "0xm1", true)
	occupied(h, "0xm2", false)
	port(h).SetAvailability("0xm1", Offline)
	for _, u := range aggregateValues(drain(updates)) {
		if u.Kind == ValueChanged && !u.Initial {
			t.Errorf("%v announced as a change", u.Value.Data)
		}
	}
	if got := valueOf(h, id, "occupancy").Data; got != false {
		t.Errorf("any = %v, want false", got)
	}
}
