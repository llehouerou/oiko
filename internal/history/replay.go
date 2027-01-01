package history

import (
	"time"

	"github.com/llehouerou/oiko/internal/automation"
	"github.com/llehouerou/oiko/internal/home"
)

var _ automation.History = (*Store)(nil)

// Recorded reads what a Day replay is made of (ADR 0061): the points of series
// over [from, to], each after the one in force at from, the Gaps, and when the
// Commands of a simulation were issued, on whatever Target.
func (s *Store) Recorded(series map[home.Ref]home.ValueType, from, to time.Time) (automation.Recorded, error) {
	r := automation.Recorded{Series: map[home.Ref][]automation.Point{}}
	ids, err := s.seriesIDs()
	if err != nil {
		return r, err
	}
	lo, hi := from.UnixNano(), to.UnixNano()
	for ref, typ := range series {
		ps, err := s.read(ids[key(ref)], true, lo, hi, -1)
		if err != nil {
			return r, err
		}
		for _, p := range decoded(Series{Ref: ref, Type: typ}, ps) {
			r.Series[ref] = append(r.Series[ref], automation.Point{At: time.Unix(0, p.ts), Data: p.value})
		}
	}
	gaps, err := s.gaps(lo, hi)
	if err != nil {
		return r, err
	}
	for _, g := range gaps {
		r.Gaps = append(r.Gaps, automation.Span{From: time.Unix(0, g.Start), To: time.Unix(0, g.End)})
	}
	rows, err := s.db.Query(`SELECT time FROM commands WHERE time BETWEEN ? AND ? AND json_extract(command, '$.origin.simulated')`, lo, hi)
	if err != nil {
		return r, err
	}
	defer rows.Close()
	for rows.Next() {
		var at int64
		if err := rows.Scan(&at); err != nil {
			return r, err
		}
		r.Simulated = append(r.Simulated, time.Unix(0, at))
	}
	return r, rows.Err()
}
