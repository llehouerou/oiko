import { roles } from '../../roles'
import { targetKind, type Entry } from '../../targets'
import type { Target } from '../../types'
import { clock } from '../runtime'
import type { StepKind } from '.'
import { Hint, Targets, type FormProps } from './fields'

// What a Day replay switches: a Device's Function whose main control is on/off.
export const replayable = (e: Entry) => targetKind(e.target) === 'function' && roles(e).control?.type === 'binary'

// A day of History, "2006-01-02", as it reads.
const date = (day: string) => new Date(`${day}T12:00`).toLocaleDateString([], { weekday: 'short', day: 'numeric', month: 'short' })

// While enabled, replays a past day of its targets' History, another every
// day. It remembers the day and what is left of it.
export const dayReplay: StepKind = {
  label: 'Day replay',
  group: 'Timing',
  inputs: ['enable', 'disable'],
  outputs: [],
  params: () => ({ targets: [] }),
  Form: DayReplayForm,
  summary: (p, targets) => [((p.targets ?? []) as Target[]).map((t) => targets.name(t)).join(', ')].filter(Boolean),
  stateful: () => true,
  badge: (s, _, now) => {
    if (!s.enabled || !s.replay) return null
    const { day, moments, until, why } = s.replay
    if (!day) return `no day picked yet${why ? `: ${why}` : ''}`
    const next = moments?.[0]
    return `replaying ${date(day)} — ${next ? `next change ${clock(next.at, now)}` : `another ${clock(until, now)}`}`
  },
}

function DayReplayForm({ p, set, targets }: FormProps) {
  return (
    <>
      <Targets value={p.targets ?? []} onChange={(targets) => set({ targets })} targets={targets} offer={replayable} />
      <Hint>Replays a past day of these lights, and switches them off and on as it went. Disabling leaves them as they are.</Hint>
    </>
  )
}
