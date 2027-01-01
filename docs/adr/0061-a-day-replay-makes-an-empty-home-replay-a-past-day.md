# A Day replay makes an empty home replay a past day of its lights

A Presence simulation draws blocks at random in a window, which does not look lived in: a real living room is lit once, from dusk to bedtime, rooms follow each other and bedrooms go last, while random blocks leave the house dark for minutes at dusk, light every lamp together and stop early. A past day of the History has all of that without modelling it. So a new Step, Day replay, switches its targets as they went on a real day. The Presence simulation stays as it is, for a home without enough History.

Its only param is its `targets`: Functions of Devices whose main control is a settable binary, lights and plugs. Not Aggregates, which would hide which lamp was on. It has the inputs `enable` and `disable`, and issues its Commands itself.

A day runs from 04:00 to 04:00 local time. When enabled and at each 04:00, it draws one of the days of the last 90 that are:

- over before today, with no Gap longer than 5 min;
- not simulated;
- lived in: its targets lit, in all, at least half the median of the other such days, which drops days away and evenings out. A target counts only on a day it was switched on or off, so one left on, as an always-on plug is, makes no day look lived in.

It prefers the same weekday, and takes no day twice since it was enabled while another is left. With no such day it does nothing, says so in the Trace and on its badge, and tries again the next day.

The day replayed is each target's ons and offs, a light's brightness and colour as settled 15 s after a switch-on, and later ones that held 5 min. Ons and offs shorter than 1 min are dropped. A lamp counts as off while its Device was reported offline, as one cut at the wall switch (ADR 0060). Changes keep their wall clock time, shifted by one offset of at most 10 min for the whole day, and those within 2 s of each other are made in one Run, which also keeps a busy day clear of the runaway guard.

A Command refused with its brightness or colour, as after a lamp was replaced, is issued again with its on/off alone: the lamp is switched, and the Trace keeps the refusal.

Enabling brings the targets to what the day shows at that time, on and off. Disabling leaves them as they are: somebody just came home. The day and what is left of it are remembered across restarts; changes due while Oiko was down come down to the latest state of each target.

A Command's Origin gains `simulated`, set on the Commands of a Day replay and of a Run in which a Presence simulation fired. A day with such a Command, on any Target, is not replayed. An addition to the API and to `history.db`, needing no migration (ADR 0019); it amends ADR 0031, an Origin recording more than an identity.

The History is read off the engine's goroutine, so no other Automation waits for it. A read that fails, or has not answered after 5 min, is logged and shown on the badge; the Step tries again every 5 min until one answers or the day is over, and never starts a read while its last one is still running.

## Considered Options

- **Random blocks tuned by hand**, such as one Presence simulation per room with its own window: the order between rooms, bedtimes and their weekly rhythm are written out by hand, and drift with the seasons.
- **A statistical model per room**, drawing on and off times from their distribution: never repeats, but loses what ties rooms together unless that too is modelled, far more code for a worse day.
- **Replaying exactly N days ago**: trivial, but N days ago may be a Gap, a day away or itself simulated, and a long absence replays the replay.
- **Recording a scenario** when asked: exact, but to be thought of before leaving, redone as the seasons change, and one day repeated every evening is what gives a simulation away.

## Consequences

- It needs History: a new home, or a lamp just added, has little to replay.
- What the lights do while the home is empty is what they did while it was lived in, bedtime and the night's trips to the bathroom included, to anyone watching from outside.
- Other Automations acting on the same lamps still run, and what they do is neither undone nor marked as simulated; a day they acted on is replayed with it.
- A Run a Timer or a button starts after a Presence simulation's is another Run: its Commands are not marked.
- Days simulated before this release are not marked and may be replayed, until they are older than 90 days.
- Editing its targets takes full effect at the next 04:00: a target added is not in the day under way.
