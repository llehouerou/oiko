package automation

// What a Day replay replays (ADR 0061) is built by the functions here, without
// an engine: ReadDays reads the History, EligibleDays keeps the past days
// worth replaying, ChooseDay draws one and DaySchedule lays it over today. A
// day runs from dayStartHour to dayStartHour on the wall clock, and is named
// "2006-01-02" after the date it starts on.

import (
	"maps"
	"math/rand/v2"
	"reflect"
	"slices"
	"time"

	"github.com/llehouerou/oiko/internal/home"
)

const (
	dayStartHour = 4
	lookback     = 90               // days back a day is picked from
	maxGap       = 5 * time.Minute  // of a day's History still whole
	minHeld      = time.Minute      // a shorter on or off is dropped
	settleAfter  = 15 * time.Second // a switch-on's brightness and colour have settled
	minAdjusted  = 5 * time.Minute  // a brightness or colour changed later, held less, is dropped
	together     = 2 * time.Second  // changes this close are made in one Run
	jitter       = 10 * time.Minute
	margin       = 24 * time.Hour // read around a replayed day, for what it starts and ends with
)

// History is what the engine reads of the History.
type History interface {
	// Recorded reads the points of each series, by the type of its Values,
	// over [from, to], with the point in force at from. A Ref to Capability ""
	// is its Target's Availability.
	Recorded(series map[home.Ref]home.ValueType, from, to time.Time) (Recorded, error)
}

// Recorded is what a History holds over a range.
type Recorded struct {
	Series    map[home.Ref][]Point // the earliest first
	Gaps      []Span
	Simulated []time.Time // when the Commands of a simulation were issued
}

// Point is a Value from when it was recorded.
type Point struct {
	At   time.Time
	Data any
}

// Span is a span of time, such as a Gap.
type Span struct{ From, To time.Time }

// ReplayTarget is a Function a Day replay switches, and its on/off
// Capability.
type ReplayTarget struct {
	Target  home.Target
	Control string
}

// ReplayTargetOf is t, the Function fn, as a Day replay takes it: one whose
// main control is a settable binary.
func ReplayTargetOf(t home.Target, fn home.Function) (ReplayTarget, bool) {
	for _, c := range fn.Capabilities {
		if fn.Roles[c.Key] == home.RoleControl && c.Type == home.Binary && c.Access.Settable {
			return ReplayTarget{t, c.Key}, true
		}
	}
	return ReplayTarget{}, false
}

// Day is a past day worth replaying, and how long its targets switched that
// day were lit in all.
type Day struct {
	Date    string
	Weekday time.Weekday
	Lit     time.Duration
}

// Moment is what a Day replay does in one Run.
type Moment struct {
	At      time.Time `json:"at"`
	Changes []Change  `json:"changes"`
}

// Change is the state a target takes: its on/off and, while on, its
// brightness and colour.
type Change struct {
	Target home.Target    `json:"target"`
	Values map[string]any `json:"values"` // never modified
}

// dayStart is when the day under way at t started.
func dayStart(t time.Time) time.Time {
	y, m, d := t.Date()
	if t.Hour() < dayStartHour {
		d--
	}
	return time.Date(y, m, d, dayStartHour, 0, 0, 0, t.Location())
}

// ReadDays reads from h what EligibleDays and DaySchedule need to replay
// targets at now, whose location is the home's.
func ReadDays(h History, targets []ReplayTarget, now time.Time) (Recorded, error) {
	series := map[home.Ref]home.ValueType{}
	for _, t := range targets {
		series[t.Target.Ref(t.Control)] = home.Binary
		series[t.Target.Ref("")] = home.Enum
		series[t.Target.Ref("brightness")] = home.Numeric
		series[t.Target.Ref("color_temp")] = home.Numeric
		series[t.Target.Ref("color_hs")] = home.Composite
		series[t.Target.Ref("color_mode")] = home.Enum
	}
	return h.Recorded(series, dayStart(now).AddDate(0, 0, -lookback), now)
}

// EligibleDays is the past days of r worth replaying at now, the latest
// first: over before today, whole, not simulated, and lived in.
func EligibleDays(r Recorded, targets []ReplayTarget, now time.Time) []Day {
	var lit, switches [][]switched
	var first time.Time // when the History of any of the targets begins
	for _, t := range targets {
		l := r.lit(t, time.Time{}, now)
		if len(l) > 0 && (first.IsZero() || l[0].at.Before(first)) {
			first = l[0].at
		}
		s := debounced(l)
		if len(s) > 0 && s[0].at.Equal(l[0].at) {
			s = s[1:] // what was first recorded of it is no switch
		}
		lit, switches = append(lit, l), append(switches, s)
	}
	today := dayStart(now)
	var days []Day
	for i := 1; i <= lookback && !first.IsZero(); i++ {
		start, end := today.AddDate(0, 0, -i), today.AddDate(0, 0, 1-i)
		if start.Before(first) {
			break
		}
		if slices.ContainsFunc(r.Gaps, func(g Span) bool { return within(g.From, g.To, start, end) > maxGap }) ||
			slices.ContainsFunc(r.Simulated, func(at time.Time) bool { return !at.Before(start) && at.Before(end) }) {
			continue
		}
		d := Day{Date: start.Format(time.DateOnly), Weekday: start.Weekday()}
		for t, l := range lit {
			// One left on all day, as an always-on plug is, tells nothing of
			// who was home.
			if !slices.ContainsFunc(switches[t], func(s switched) bool { return !s.at.Before(start) && s.at.Before(end) }) {
				continue
			}
			for i, s := range l {
				if s.on {
					off := end
					if i+1 < len(l) {
						off = l[i+1].at
					}
					d.Lit += max(within(s.at, off, start, end), 0)
				}
			}
		}
		days = append(days, d)
	}
	return livedIn(days)
}

// within is how much of [from, to) lies in [start, end); negative if they are
// apart.
func within(from, to, start, end time.Time) time.Duration {
	if from.Before(start) {
		from = start
	}
	if to.After(end) {
		to = end
	}
	return to.Sub(from)
}

// livedIn drops the days nobody seemed home: not lit at all, or less than
// half the median of the others.
func livedIn(days []Day) []Day {
	var lived []Day
	for i, d := range days {
		var others []time.Duration
		for j, o := range days {
			if j != i {
				others = append(others, o.Lit)
			}
		}
		slices.Sort(others)
		var median time.Duration
		if n := len(others); n > 0 {
			median = (others[(n-1)/2] + others[n/2]) / 2
		}
		if d.Lit > 0 && 2*d.Lit >= median {
			lived = append(lived, d)
		}
	}
	return lived
}

// ChooseDay draws one of days: one not in used while there is one, of the
// same weekday if there is one. There is none without days.
func ChooseDay(days []Day, weekday time.Weekday, used []string, r *rand.Rand) (string, bool) {
	keep := func(from []Day, ok func(Day) bool) []Day {
		var kept []Day
		for _, d := range from {
			if ok(d) {
				kept = append(kept, d)
			}
		}
		if kept == nil {
			return from
		}
		return kept
	}
	pool := keep(days, func(d Day) bool { return !slices.Contains(used, d.Date) })
	pool = keep(pool, func(d Day) bool { return d.Weekday == weekday })
	if len(pool) == 0 {
		return "", false
	}
	return pool[r.IntN(len(pool))].Date, true
}

// DaySchedule lays day, one of EligibleDays', over the day under way at now,
// at the same times of day shifted by offset. Its first Moment is the state
// of every target at the start of the day; changes within together of a
// Moment's first are part of it.
func DaySchedule(r Recorded, targets []ReplayTarget, day string, now time.Time, offset time.Duration) []Moment {
	date, err := time.ParseInLocation(time.DateOnly, day, now.Location())
	if err != nil {
		return nil
	}
	from := dayStart(date.Add(12 * time.Hour))
	to, start := from.AddDate(0, 0, 1), dayStart(now)
	end := start.AddDate(0, 0, 1)

	var initial []Change
	type change struct {
		at time.Time // on the day replayed
		Change
	}
	var changes []change
	for _, t := range targets {
		state := map[string]any{t.Control: false}
		for _, p := range r.changes(t, from, to, now) {
			values := p.Data.(map[string]any)
			switch {
			case !p.At.After(from):
				state = values
			case p.At.Before(to):
				changes = append(changes, change{p.At, Change{t.Target, values}})
			}
		}
		initial = append(initial, Change{t.Target, state})
	}
	slices.SortStableFunc(changes, func(a, b change) int { return a.at.Compare(b.at) })

	moments := []Moment{{start, initial}}
	last := start
	for _, c := range changes {
		// The same wall clock, today: never back, as a DST change could have it.
		at := onDay(c.at, from, start)
		if at.Before(last) {
			at = last
		}
		last = at
		if at = at.Add(offset); at.Before(start) {
			at = start
		}
		if !at.Before(end) {
			break
		}
		if at.Sub(moments[len(moments)-1].At) > together {
			moments = append(moments, Moment{At: at})
		}
		m := &moments[len(moments)-1]
		m.Changes = put(m.Changes, c.Change)
	}
	return moments
}

// onDay is the wall clock of t, of the day started at from, on the day
// started at to.
func onDay(t, from, to time.Time) time.Time {
	t = t.In(from.Location())
	y, m, d := to.Date()
	if t.Day() != from.Day() {
		d++
	}
	return time.Date(y, m, d, t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), to.Location())
}

// put sets c in changes, over an earlier one of the same target.
func put(changes []Change, c Change) []Change {
	if i := slices.IndexFunc(changes, func(o Change) bool { return o.Target == c.Target }); i >= 0 {
		changes[i] = c
		return changes
	}
	return append(changes, c)
}

// dueChanges takes the Moments due at now off moments: the latest state each
// target has in them.
func dueChanges(moments []Moment, now time.Time) (due []Change, rest []Moment) {
	n := 0
	for ; n < len(moments) && !moments[n].At.After(now); n++ {
		for _, c := range moments[n].Changes {
			due = put(due, c)
		}
	}
	return due, moments[n:]
}

// switched is when a target turned on or off.
type switched struct {
	at time.Time
	on bool
}

// between is the points from the one in force at from, or the latest before it
// that tells something, to to.
func between(points []Point, from, to time.Time) []Point {
	i := max(after(points, from)-1, 0)
	for i > 0 && points[i].Data == string(home.Unknown) {
		i--
	}
	return points[i:after(points, to)]
}

// lit is when t was lit or dark over [from, to]: its on/off, and dark while
// its Device was reported offline, as a lamp cut at the wall is.
func (r Recorded) lit(t ReplayTarget, from, to time.Time) []switched {
	control := between(r.Series[t.Target.Ref(t.Control)], from, to)
	availability := between(r.Series[t.Target.Ref("")], from, to)
	var lit []switched
	on, offline := false, false
	for len(control) > 0 || len(availability) > 0 {
		var at time.Time
		if len(availability) == 0 || len(control) > 0 && !control[0].At.After(availability[0].At) {
			at, on, control = control[0].At, control[0].Data == true, control[1:]
		} else {
			// Unknown, a Bridge's outage, changes nothing (ADR 0060).
			switch availability[0].Data {
			case string(home.Offline):
				offline = true
			case string(home.Online):
				offline = false
			}
			at, availability = availability[0].At, availability[1:]
		}
		if now := on && !offline; len(lit) == 0 || lit[len(lit)-1].on != now {
			lit = append(lit, switched{at, now})
		}
	}
	return lit
}

// debounced drops the ons and offs that held less than minHeld. It starts
// dark.
func debounced(lit []switched) []switched {
	var kept []switched
	on := false
	for i, s := range lit {
		if s.on != on && (i == len(lit)-1 || lit[i+1].at.Sub(s.at) >= minHeld) {
			kept, on = append(kept, s), s.on
		}
	}
	return kept
}

// changes is the changes a replay of [start, end) makes of t, and the one
// leading to its state at start, each a Point whose Data is the state it
// leaves t in. now is when the History was read. Only what is within margin of
// the day is looked at, however long the History.
func (r Recorded) changes(t ReplayTarget, start, end, now time.Time) []Point {
	lo, hi := start.Add(-margin), end.Add(margin)
	lit := debounced(r.lit(t, lo, hi))
	brightness := r.Series[t.Target.Ref("brightness")]
	var changes []Point
	for i, s := range lit {
		off := now
		if i+1 < len(lit) {
			off = lit[i+1].at
		} else if hi.Before(off) {
			off = hi
		}
		if !off.After(start) || !s.at.Before(end) {
			continue // over before, or begun after
		}
		if !s.on {
			changes = append(changes, Point{s.at, map[string]any{t.Control: false}})
			continue
		}
		from := s.at.Add(settleAfter)
		if from.Before(lo) {
			from = lo // on for long: only its latest adjustments matter
		}
		adjusted := append(held(brightness, from, off), held(r.colours(t.Target, from, off), from, off)...)
		slices.SortStableFunc(adjusted, func(a, b Point) int { return a.At.Compare(b.At) })
		values := map[string]any{t.Control: true}
		adjust := func(p Point) {
			if c, ok := p.Data.(colour); ok {
				delete(values, "color_temp")
				delete(values, "color_hs")
				values[c.key] = c.value
			} else {
				values["brightness"] = p.Data
			}
		}
		for ; len(adjusted) > 0 && adjusted[0].At.Equal(from); adjusted = adjusted[1:] {
			adjust(adjusted[0])
		}
		changes = append(changes, Point{s.at, values})
		for _, p := range adjusted {
			values = maps.Clone(values)
			adjust(p)
			changes = append(changes, Point{p.At, values})
		}
	}
	return changes
}

// inForce is the Point of points in force at t.
func inForce(points []Point, t time.Time) (Point, bool) {
	i := after(points, t)
	if i == 0 {
		return Point{}, false
	}
	return points[i-1], true
}

// after is the index of the first of points after t.
func after(points []Point, t time.Time) int {
	i, found := slices.BinarySearchFunc(points, t, func(p Point, t time.Time) int { return p.At.Compare(t) })
	if found {
		i++
	}
	return i
}

// held is what a replay keeps of points for a target on from from to off: the
// one in force at from, then each that held minAdjusted and differs from the
// one kept before it.
func held(points []Point, from, off time.Time) []Point {
	var kept []Point
	if p, ok := inForce(points, from); ok && from.Before(off) {
		kept = append(kept, Point{from, p.Data})
	}
	for i := after(points, from); i < len(points) && points[i].At.Before(off); i++ {
		p := points[i]
		until := off
		if i+1 < len(points) && points[i+1].At.Before(off) {
			until = points[i+1].At
		}
		if until.Sub(p.At) >= minAdjusted && (len(kept) == 0 || !reflect.DeepEqual(kept[len(kept)-1].Data, p.Data)) {
			kept = append(kept, p)
		}
	}
	return kept
}

// colour is a light's white temperature or colour, whichever it shows.
type colour struct {
	key   string
	value any
}

// colourAt is the colour of t at at: as its color_mode tells, or else the one
// recorded last.
func (r Recorded) colourAt(t home.Target, at time.Time) (colour, bool) {
	temp, hasTemp := inForce(r.Series[t.Ref("color_temp")], at)
	hs, hasHS := inForce(r.Series[t.Ref("color_hs")], at)
	mode, _ := inForce(r.Series[t.Ref("color_mode")], at)
	var coloured bool
	switch mode.Data {
	case "color_temp":
	case "hs", "xy":
		coloured = true
	default:
		coloured = hasHS && (!hasTemp || hs.At.After(temp.At))
	}
	if coloured {
		return colour{"color_hs", hs.Data}, hasHS
	}
	return colour{"color_temp", temp.Data}, hasTemp
}

// colours is the colour of t from from to off, each a Point whose Data is a
// colour.
func (r Recorded) colours(t home.Target, from, off time.Time) []Point {
	times := []time.Time{from}
	for _, key := range []string{"color_temp", "color_hs", "color_mode"} {
		points := r.Series[t.Ref(key)]
		for i := after(points, from); i < len(points) && points[i].At.Before(off); i++ {
			times = append(times, points[i].At)
		}
	}
	slices.SortFunc(times, time.Time.Compare)
	var colours []Point
	for _, at := range times {
		if c, ok := r.colourAt(t, at); ok && (len(colours) == 0 || !reflect.DeepEqual(colours[len(colours)-1].Data, c)) {
			colours = append(colours, Point{at, c})
		}
	}
	return colours
}
