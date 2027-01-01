package automation

import (
	"errors"
	"log"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/llehouerou/oiko/internal/home"
)

// retryAfter is how long a read of the History has to answer, and how long
// after a failed or late one the next is due.
const retryAfter = 5 * time.Minute

// Why a Day replay has no day picked, short enough for its badge.
const (
	noPastDay  = "no past day to replay"
	unreadable = "History unreadable"
	unanswered = "History not answering"
)

// dayReplayStep, while enabled, replays on its targets a past day of theirs,
// picking another every day at dayStartHour (ADR 0061). The History is read
// aside, and the day starts once it is. Params: {targets}. Handles: enable,
// disable.
type dayReplayStep struct {
	targets []home.Target
	enabled bool
	day     string    // the day replayed; "" until one is picked
	moments []Moment  // those to come; never modified in place
	until   time.Time // when the next day starts
	used    []string  // the days replayed since it was enabled
	why     string    // why no day is picked, once known; kept until a read does better
	ready   *dayRead  // what was read, awaiting its Run
	reading int       // counts days picked and forgets: a read overtaken is dropped
	due               // its next Moment, the next day, what was read, or the next try
}

// dayRead is what a Day replay read of the History.
type dayRead struct {
	targets []ReplayTarget // those of its targets it can switch
	rec     Recorded
	days    []Day
	err     error
}

// replayKey names a Day replay Step across edits of its Automation.
type replayKey struct{ automation, step string }

// ReplayState is what a Day replay remembers while enabled.
type ReplayState struct {
	Day     string    `json:"day,omitempty"`
	Until   time.Time `json:"until"`
	Moments []Moment  `json:"moments,omitempty"`
	Used    []string  `json:"used,omitempty"`
	Why     string    `json:"why,omitempty"` // why no day is picked, once known
}

type dayReplayParams struct {
	Targets []home.Target `json:"targets"`
}

func parseDayReplay(s *step, p dayReplayParams, _ *Place) error {
	if len(p.Targets) == 0 {
		return errors.New("no targets")
	}
	if slices.ContainsFunc(p.Targets, func(t home.Target) bool { return t.Function() == "" }) {
		return errors.New("a day replay switches Functions of Devices only")
	}
	s.kind = &dayReplayStep{targets: p.Targets}
	s.targets = p.Targets
	return nil
}

func (s *dayReplayStep) reached(x visit, in int) {
	r := x.record()
	switch {
	case in == 0 && !s.enabled:
		s.enabled = true
		s.pick(x.e, x.now())
		r.Action = "enable"
	case in == 1 && s.enabled:
		x.e.unschedule(&s.due)
		s.forget() // the lamps stay as they are: somebody just came home
		x.e.touch()
		r.Action = "disable"
	}
}

func (s *dayReplayStep) arm(*Engine) {}

// expired starts a Run once a day was read, and at each Moment; a new day
// first reads the History, again while no read has answered.
func (s *dayReplayStep) expired(e *Engine) (home.Trigger, int, bool) {
	now := e.now()
	if s.ready != nil {
		return home.Trigger{Time: s.at}, 0, true
	}
	if !now.Before(s.until) {
		s.pick(e, now)
		return home.Trigger{}, 0, false
	}
	if s.day == "" {
		if e.reading[s.key()] {
			s.say(e, unanswered, nil)
		}
		s.ask(e, now)
		return home.Trigger{}, 0, false
	}
	n := 0
	for n < len(s.moments) && !s.moments[n].At.After(now) {
		n++
	}
	return home.Trigger{Time: s.at, Skipped: max(n-1, 0)}, 0, true
}

// perform issues the Commands due: those of the Moments reached, starting the
// day just read if there is one.
func (s *dayReplayStep) perform(x visit) {
	now := x.now()
	var again time.Time // after a failed read
	if read := s.ready; read != nil {
		s.ready = nil
		s.start(x, read, now)
		if read.err != nil {
			again = s.retry(now)
		}
	}
	due, rest := dueChanges(s.moments, now)
	s.moments = rest
	for _, c := range due {
		if !slices.Contains(s.targets, c.Target) { // an edit may have dropped it
			continue
		}
		x.issue(c.Target, home.Request{Values: c.Values})
		// A brightness or colour the Function does not take, as after a lamp was
		// replaced, must not keep it dark.
		if r := x.record(); len(c.Values) > 1 && r.Commands[len(r.Commands)-1].Refused != "" {
			x.issue(c.Target, home.Request{Values: onOff(c.Values)})
		}
	}
	r := x.record()
	if s.day != "" {
		r.Action = "replaying " + s.day
	}
	if len(s.moments) > 0 {
		r.Until = s.moments[0].At
	}
	if again.IsZero() {
		again = s.next()
	}
	x.e.schedule(&s.due, again)
}

// onOff is values, those of a Change, without its brightness and colour.
func onOff(values map[string]any) map[string]any {
	v := maps.Clone(values)
	maps.DeleteFunc(v, func(k string, _ any) bool { return k == "brightness" || k == "color_temp" || k == "color_hs" })
	return v
}

// start picks a day of read and lays it over today.
func (s *dayReplayStep) start(x visit, read *dayRead, now time.Time) {
	r := x.record()
	var lacking []string
	for _, t := range s.targets {
		if !slices.ContainsFunc(read.targets, func(o ReplayTarget) bool { return o.Target == t }) {
			lacking = append(lacking, x.e.targets.Name(t))
		}
	}
	if len(lacking) > 0 {
		r.Error = "no on/off to switch: " + strings.Join(lacking, ", ")
	}
	if read.err != nil {
		r.Error = "reading the History: " + read.err.Error()
		return
	}
	day, ok := ChooseDay(read.days, dayStart(now).Weekday(), s.used, x.e.rand)
	if !ok {
		s.say(x.e, noPastDay, nil)
		r.Action = noPastDay
		return
	}
	if slices.Contains(s.used, day) { // none other is left: around again
		s.used = nil
	}
	oldest := dayStart(now).AddDate(0, 0, -lookback).Format(time.DateOnly)
	s.used = append(slices.DeleteFunc(slices.Clone(s.used), func(d string) bool { return d < oldest }), day)
	offset := time.Duration(x.e.rand.Int64N(int64(2*jitter)+1)) - jitter
	s.why = ""
	s.day, s.moments = day, DaySchedule(read.rec, read.targets, day, now, offset)
	s.until = dayStart(now).AddDate(0, 0, 1)
}

// pick drops what is left of the day under way and reads the History for
// another.
func (s *dayReplayStep) pick(e *Engine, now time.Time) {
	s.day, s.moments, s.ready = "", nil, nil
	s.until = dayStart(now).AddDate(0, 0, 1)
	s.reading++
	s.ask(e, now)
}

// ask reads the History aside, so that no Automation waits for it, unless a
// read of the Step is still running: never a second one. The Step comes due
// with what it found, or else at retry. Callers hold e.mu.
func (s *dayReplayStep) ask(e *Engine, now time.Time) {
	e.schedule(&s.due, s.retry(now))
	key := s.key()
	if e.reading[key] {
		return
	}
	e.reading[key] = true
	token := s.reading
	read := &dayRead{}
	for _, t := range s.targets {
		fn, _ := e.targets.Function(t)
		if rt, ok := ReplayTargetOf(t, fn); ok {
			read.targets = append(read.targets, rt)
		}
	}
	history := e.history
	e.reads.Go(func() {
		read.rec, read.err = ReadDays(history, read.targets, now)
		if read.err == nil {
			read.days = EligibleDays(read.rec, read.targets, now)
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		delete(e.reading, key)
		if s.reading != token { // disabled, edited or a day later
			if w := e.waiting(key); w != nil {
				w.ask(e, e.now())
			}
			return
		}
		if read.err != nil {
			if s.why == unreadable { // said already: it tries again
				return
			}
			s.say(e, unreadable, read.err)
		}
		s.ready = read
		e.schedule(&s.due, now) // past already: at once
	})
}

// retry is when to try again after now: soon, but no later than the next day.
func (s *dayReplayStep) retry(now time.Time) time.Time {
	if at := now.Add(retryAfter); at.Before(s.until) {
		return at
	}
	return s.until
}

// say keeps why no day is picked, and logs it when it changes, with err, the
// failure behind it, if any. Callers hold e.mu.
func (s *dayReplayStep) say(e *Engine, why string, err error) {
	if why == s.why {
		return
	}
	s.why = why
	e.touch()
	detail := ""
	if err != nil {
		detail = ": " + err.Error()
	}
	log.Printf("automation %q: day replay: %s%s", s.a.doc.Name, why, detail)
}

func (s *dayReplayStep) key() replayKey { return replayKey{s.a.doc.ID, s.a.doc.Steps[s.step].ID} }

// waiting is the Day replay Step named key if it wants a read: enabled, with
// no day. Callers hold e.mu.
func (e *Engine) waiting(key replayKey) *dayReplayStep {
	i := e.find(key.automation)
	if i < 0 {
		return nil
	}
	a := e.autos[i]
	for j, s := range a.steps {
		if k, ok := s.kind.(*dayReplayStep); ok && a.doc.Steps[j].ID == key.step && k.enabled && k.day == "" && k.ready == nil {
			return k
		}
	}
	return nil
}

// next is when it is next due: at its next Moment, or at the next day.
func (s *dayReplayStep) next() time.Time {
	if len(s.moments) > 0 {
		return s.moments[0].At
	}
	return s.until
}

func (s *dayReplayStep) save(st *StepState) {
	if s.enabled {
		st.Enabled = true
		st.Replay = &ReplayState{s.day, s.until, s.moments, s.used, s.why}
	}
}

// restore resumes an enabled replay: the Moments due while Oiko was down
// collapse into one Run, and a day gone by is replaced.
func (s *dayReplayStep) restore(e *Engine, st StepState) {
	if !st.Enabled || st.Replay == nil {
		return
	}
	s.enabled = true
	s.day, s.until, s.moments, s.used, s.why = st.Replay.Day, st.Replay.Until, st.Replay.Moments, st.Replay.Used, st.Replay.Why
	now := e.now()
	switch {
	case !now.Before(s.until):
		e.schedule(&s.due, s.until)
	case s.day == "": // none picked yet
		s.ask(e, now)
	default:
		at := s.next()
		for _, m := range s.moments {
			if !m.At.After(now) {
				at = m.At
			}
		}
		e.schedule(&s.due, at)
	}
}

func (s *dayReplayStep) forget() {
	s.enabled, s.day, s.moments, s.until, s.used, s.why, s.ready = false, "", nil, time.Time{}, nil, "", nil
	s.reading++
}
