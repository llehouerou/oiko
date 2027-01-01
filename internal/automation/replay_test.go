package automation

import (
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/llehouerou/oiko/internal/home"
)

var (
	living  = home.TargetDevice("living", "light")
	bedroom = home.TargetDevice("bedroom", "light")
	office  = home.TargetDevice("office", "switch")

	replayed3 = []ReplayTarget{{living, "state"}, {bedroom, "state"}, {office, "state"}}
)

// recording is a made-up History, built point by point.
type recording struct{ Recorded }

func newRecording() *recording {
	return &recording{Recorded{Series: map[home.Ref][]Point{}}}
}

func (r *recording) set(t home.Target, capability string, at time.Time, data any) *recording {
	ref := t.Ref(capability)
	r.Series[ref] = append(r.Series[ref], Point{at, data})
	slices.SortStableFunc(r.Series[ref], func(a, b Point) int { return a.At.Compare(b.At) })
	return r
}

// lit switches t on at from and off at to.
func (r *recording) lit(t home.Target, from, to time.Time) *recording {
	return r.set(t, "state", from, true).set(t, "state", to, false)
}

// dark records every target off at at: where the History begins.
func (r *recording) dark(at time.Time) *recording {
	for _, t := range replayed3 {
		r.set(t.Target, "state", at, false)
	}
	return r
}

// evenings records an evening of June for each day given: the living room, the
// office with it, then the bedroom, which goes last.
func (r *recording) evenings(days ...int) *recording {
	for _, d := range days {
		r.lit(living, at(d, 18, 15), at(d, 23, 20))
		r.lit(office, at(d, 18, 15).Add(time.Second), at(d, 20, 0))
		r.lit(bedroom, at(d, 22, 0), at(d, 23, 40))
	}
	return r
}

func dates(days []Day) []string {
	var s []string
	for _, d := range days {
		s = append(s, d.Date[len("2026-06-"):])
	}
	return s
}

func eligible(r *recording, now time.Time) []string {
	return dates(EligibleDays(r.Recorded, replayed3, now))
}

func TestEligibleDaysAreWholeLivedInAndNotSimulated(t *testing.T) {
	r := newRecording().dark(at(8, 3, 0)).evenings(8, 9, 11, 12, 13, 14, 15)
	r.lit(living, at(10, 12, 0), at(10, 12, 20)) // away that day
	r.Gaps = []Span{
		{at(9, 12, 0), at(9, 12, 4)},  // a restart
		{at(11, 3, 0), at(11, 4, 30)}, // over two days
		{at(13, 19, 0), at(13, 19, 20)},
	}
	r.Simulated = []time.Time{at(15, 2, 0)} // of the day started on the 14th
	// The 15th is today's; the 10th is away; the 11th and 13th have Gaps; the
	// 14th was simulated.
	if got, want := eligible(r, at(15, 19, 0)), []string{"12", "09", "08"}; !slices.Equal(got, want) {
		t.Errorf("eligible %v, want %v", got, want)
	}
	// Before 04:00 it is still the 14th: the 13th is the latest day over.
	r.Simulated, r.Gaps = nil, nil
	if got := eligible(r, at(15, 2, 0)); got[0] != "13" {
		t.Errorf("at 02:00, eligible %v, want the 13th first", got)
	}
}

func TestTooLittleHistoryLeavesNoDay(t *testing.T) {
	if got := eligible(newRecording(), at(15, 19, 0)); got != nil {
		t.Errorf("without History: %v", got)
	}
	// It begins during the 13th, whose start is unknown.
	r := newRecording().dark(at(13, 12, 0)).evenings(13, 14)
	if got, want := eligible(r, at(15, 19, 0)), []string{"14"}; !slices.Equal(got, want) {
		t.Errorf("eligible %v, want %v", got, want)
	}
	if got := eligible(newRecording().dark(at(14, 12, 0)).evenings(14), at(15, 19, 0)); got != nil {
		t.Errorf("only a part of a day: %v", got)
	}
}

func TestEligibleDaysLookBack90Days(t *testing.T) {
	r := newRecording().dark(at(15-200, 3, 0))
	for d := 15 - 120; d < 15; d++ {
		r.evenings(d)
	}
	if got := len(EligibleDays(r.Recorded, replayed3, at(15, 19, 0))); got != 90 {
		t.Errorf("%d days, want 90", got)
	}
}

func TestChooseDayPrefersTheWeekdayAndDoesNotRepeat(t *testing.T) {
	days := []Day{{Date: "2026-06-08", Weekday: time.Monday}, {Date: "2026-06-09", Weekday: time.Tuesday},
		{Date: "2026-06-10", Weekday: time.Wednesday}, {Date: "2026-06-01", Weekday: time.Monday}}
	r := rand.New(rand.NewPCG(1, 2))
	for range 20 {
		var used []string
		for i, monday := range []bool{true, true, false, false} {
			day, ok := ChooseDay(days, time.Monday, used, r)
			if !ok || slices.Contains(used, day) || (day == "2026-06-08" || day == "2026-06-01") != monday {
				t.Fatalf("pick %d: %q %v after %v", i, day, ok, used)
			}
			used = append(used, day)
		}
		// None is left: any again, still of the weekday.
		if day, ok := ChooseDay(days, time.Tuesday, used, r); !ok || day != "2026-06-09" {
			t.Fatalf("all used: %q %v", day, ok)
		}
	}
	if day, ok := ChooseDay(nil, time.Monday, nil, r); ok {
		t.Errorf("without days: %q", day)
	}
}

// shown lists the Moments as "15:04:05 target=values …" in the order of
// replayed3.
func shown(moments []Moment) []string {
	var lines []string
	for _, m := range moments {
		line := m.At.Format("02 15:04:05")
		for _, c := range m.Changes {
			line += " " + string(c.Target.Device()) + "=" + valuesOf(c.Values)
		}
		lines = append(lines, line)
	}
	return lines
}

func valuesOf(v map[string]any) string {
	if v["state"] != true {
		return "off"
	}
	s := "on"
	if b, ok := v["brightness"]; ok {
		s += "," + jsonOf(b)
	}
	if k, ok := v["color_temp"]; ok {
		s += ",temp " + jsonOf(k)
	}
	if k, ok := v["color_hs"]; ok {
		s += ",hs " + jsonOf(k)
	}
	return s
}

func check(t *testing.T, got []Moment, want ...string) {
	t.Helper()
	if g := shown(got); !slices.Equal(g, want) {
		t.Errorf("schedule:\n got  %q\n want %q", g, want)
	}
}

func TestDayScheduleKeepsOrderAndChangesLampsTogether(t *testing.T) {
	r := newRecording().dark(at(8, 3, 0)).evenings(8)
	check(t, DaySchedule(r.Recorded, replayed3, "2026-06-08", at(15, 19, 0), 0),
		"15 04:00:00 living=off bedroom=off office=off",
		"15 18:15:00 living=on office=on", // a second apart
		"15 20:00:00 office=off",
		"15 22:00:00 bedroom=on",
		"15 23:20:00 living=off",
		"15 23:40:00 bedroom=off")
	check(t, DaySchedule(r.Recorded, replayed3, "2026-06-08", at(15, 19, 0), -7*time.Minute),
		"15 04:00:00 living=off bedroom=off office=off",
		"15 18:08:00 living=on office=on",
		"15 19:53:00 office=off",
		"15 21:53:00 bedroom=on",
		"15 23:13:00 living=off",
		"15 23:33:00 bedroom=off")
}

func TestDayScheduleDropsFlickers(t *testing.T) {
	r := newRecording().dark(at(8, 3, 0))
	r.lit(living, at(8, 12, 0), at(8, 12, 0).Add(30*time.Second)) // a short on
	r.lit(living, at(8, 18, 0), at(8, 20, 0))
	r.lit(living, at(8, 20, 0).Add(20*time.Second), at(8, 22, 0)) // a short off
	check(t, DaySchedule(r.Recorded, replayed3[:1], "2026-06-08", at(15, 19, 0), 0),
		"15 04:00:00 living=off",
		"15 18:00:00 living=on",
		"15 22:00:00 living=off")
}

func TestDayScheduleBrightnessAndColour(t *testing.T) {
	r := newRecording().dark(at(8, 3, 0))
	s := func(h, m, sec int) time.Time { return at(8, h, m).Add(time.Duration(sec) * time.Second) }
	r.set(living, "brightness", s(3, 0, 0), 254.0).set(living, "color_temp", s(3, 0, 0), 250.0)
	r.lit(living, s(18, 0, 0), s(23, 0, 0))
	r.set(living, "brightness", s(18, 0, 2), 60.0)  // an Automation, at once
	r.set(living, "brightness", s(19, 0, 0), 90.0)  // held
	r.set(living, "brightness", s(20, 0, 0), 120.0) // not held
	r.set(living, "brightness", s(20, 2, 0), 150.0) // held
	r.set(living, "color_temp", s(21, 0, 0), 370.0)
	r.set(living, "brightness", s(22, 59, 0), 1.0) // fading out
	check(t, DaySchedule(r.Recorded, replayed3[:1], "2026-06-08", at(15, 19, 0), 0),
		"15 04:00:00 living=off",
		"15 18:00:00 living=on,60,temp 250",
		"15 19:00:00 living=on,90,temp 250",
		"15 20:02:00 living=on,150,temp 250",
		"15 21:00:00 living=on,150,temp 370",
		"15 23:00:00 living=off")
}

func TestDayScheduleColourFollowsTheColorMode(t *testing.T) {
	r := newRecording().dark(at(8, 3, 0))
	hs := map[string]any{"hue": 30.0, "saturation": 80.0}
	// A white lamp in colour mode reports a color_temp too.
	r.set(living, "color_temp", at(8, 17, 0), 250.0).set(living, "color_hs", at(8, 17, 0), hs).set(living, "color_mode", at(8, 17, 0), "hs")
	r.set(living, "color_mode", at(8, 19, 0), "color_temp").set(living, "color_temp", at(8, 19, 0), 300.0)
	r.lit(living, at(8, 18, 0), at(8, 20, 0))
	// Without a color_mode, the one recorded last.
	r.set(bedroom, "color_temp", at(8, 17, 0), 250.0).set(bedroom, "color_hs", at(8, 17, 30), hs)
	r.lit(bedroom, at(8, 18, 30), at(8, 20, 0))
	check(t, DaySchedule(r.Recorded, replayed3[:2], "2026-06-08", at(15, 19, 0), 0),
		"15 04:00:00 living=off bedroom=off",
		`15 18:00:00 living=on,hs {"hue":30,"saturation":80}`,
		`15 18:30:00 bedroom=on,hs {"hue":30,"saturation":80}`,
		"15 19:00:00 living=on,temp 300",
		"15 20:00:00 living=off bedroom=off")
}

func TestDayScheduleIsDarkWhileADeviceIsOffline(t *testing.T) {
	r := newRecording().dark(at(8, 3, 0))
	r.lit(living, at(8, 18, 0), at(8, 23, 0))
	// Cut at the wall, then the Bridge restarts, which tells nothing.
	r.set(living, "", at(8, 19, 0), "offline").set(living, "", at(8, 20, 0), "unknown").set(living, "", at(8, 21, 0), "online")
	check(t, DaySchedule(r.Recorded, replayed3[:1], "2026-06-08", at(15, 19, 0), 0),
		"15 04:00:00 living=off",
		"15 18:00:00 living=on",
		"15 19:00:00 living=off",
		"15 21:00:00 living=on",
		"15 23:00:00 living=off")
}

func TestDayScheduleAcrossMidnightAnd0400(t *testing.T) {
	r := newRecording().dark(at(7, 3, 0))
	r.lit(living, at(8, 2, 0), at(8, 4, 30))  // lit when the day starts
	r.lit(living, at(8, 23, 0), at(9, 0, 30)) // across midnight
	r.lit(living, at(9, 3, 50), at(9, 5, 0))  // across the next start
	check(t, DaySchedule(r.Recorded, replayed3[:1], "2026-06-08", at(15, 19, 0), 0),
		"15 04:00:00 living=on",
		"15 04:30:00 living=off",
		"15 23:00:00 living=on",
		"16 00:30:00 living=off",
		"16 03:50:00 living=on")
	// Shifted past the next start, a change is the next day's; shifted before
	// the start, part of it.
	check(t, DaySchedule(r.Recorded, replayed3[:1], "2026-06-08", at(15, 19, 0), 10*time.Minute),
		"15 04:00:00 living=on",
		"15 04:40:00 living=off",
		"15 23:10:00 living=on",
		"16 00:40:00 living=off")
	early := newRecording().dark(at(7, 3, 0)).lit(living, at(8, 4, 5), at(8, 6, 0))
	check(t, DaySchedule(early.Recorded, replayed3[:1], "2026-06-08", at(15, 19, 0), -10*time.Minute),
		"15 04:00:00 living=on",
		"15 05:50:00 living=off")
}

func TestDayScheduleKeepsTheWallClockAcrossDST(t *testing.T) {
	paris, err := time.LoadLocation("Europe/Paris")
	if err != nil {
		t.Fatal(err)
	}
	on := func(month time.Month, day, hour, minute int) time.Time {
		return time.Date(2026, month, day, hour, minute, 0, 0, paris)
	}
	r := newRecording().dark(on(time.March, 20, 3, 0))
	// A winter evening, whose night has a 02:30.
	r.lit(living, on(time.March, 27, 18, 0), on(time.March, 27, 23, 0))
	r.lit(living, on(time.March, 28, 2, 30), on(time.March, 28, 3, 10))
	// Replayed on the night of the change to summer time, which has none.
	got := DaySchedule(r.Recorded, replayed3[:1], "2026-03-27", on(time.March, 28, 12, 0), 0)
	for i, want := range []time.Time{on(time.March, 28, 4, 0), on(time.March, 28, 18, 0), on(time.March, 28, 23, 0)} {
		if !got[i].At.Equal(want) {
			t.Errorf("moment %d at %v, want %v", i, got[i].At, want)
		}
	}
	for i := 1; i < len(got); i++ {
		if got[i].At.Before(got[i-1].At) {
			t.Errorf("moment %d goes back: %v", i, shown(got))
		}
	}
	if last := got[len(got)-1]; last.At.Before(on(time.March, 29, 3, 0)) || last.Changes[0].Values["state"] != false {
		t.Errorf("last moment %v", shown(got))
	}
}

func TestAnAlwaysOnPlugDoesNotMakeDaysAwayLivedIn(t *testing.T) {
	r := newRecording().dark(at(8, 3, 0))
	for _, d := range []int{8, 11, 12} { // the 9th and 10th away
		r.lit(living, at(d, 18, 0), at(d, 23, 0))
	}
	r.set(office, "state", at(8, 3, 30), true)
	r.set(office, "state", at(9, 12, 0), false).set(office, "state", at(9, 12, 0).Add(20*time.Second), true) // a flicker
	if got, want := eligible(r, at(13, 19, 0)), []string{"12", "11", "08"}; !slices.Equal(got, want) {
		t.Errorf("eligible %v, want %v", got, want)
	}
}

// Cut at its wall switch, a lamp stays on in its own record: going offline
// and back is how it is switched.
func TestALampSwitchedAtTheWallIsLivedIn(t *testing.T) {
	r := newRecording().set(living, "state", at(8, 3, 0), true).set(living, "", at(8, 3, 0), "offline")
	for _, d := range []int{8, 10} {
		r.set(living, "", at(d, 18, 0), "online").set(living, "", at(d, 23, 0), "offline")
	}
	if got, want := eligible(r, at(11, 19, 0)), []string{"10", "08"}; !slices.Equal(got, want) {
		t.Errorf("eligible %v, want %v", got, want)
	}
}

// Only what is near the replayed day is looked at: what has held since long
// before it still counts.
func TestDayScheduleStartsFromWhatHeldLongBefore(t *testing.T) {
	r := newRecording().dark(at(-40, 3, 0))
	r.set(living, "brightness", at(-40, 3, 0), 254.0).set(living, "state", at(-30, 18, 0), true)
	r.set(living, "brightness", at(-20, 18, 0), 90.0)
	// Cut at the wall long ago, then a Bridge's restart.
	r.set(bedroom, "state", at(-30, 18, 0), true)
	r.set(bedroom, "", at(-20, 3, 0), "offline").set(bedroom, "", at(-10, 3, 0), "unknown")
	r.lit(living, at(8, 12, 0), at(8, 13, 0))
	check(t, DaySchedule(r.Recorded, replayed3[:2], "2026-06-08", at(15, 19, 0), 0),
		"15 04:00:00 living=on,90 bedroom=off",
		"15 13:00:00 living=off")
}
