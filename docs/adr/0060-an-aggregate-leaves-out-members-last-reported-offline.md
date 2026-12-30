# An Aggregate leaves out the members last reported offline

A Device keeps its last known Value when it drops off. A motion sensor whose batteries were removed while it said occupied stays occupied for ever, so an "any" Aggregate holding it stays true, never turns true again, and the Automation it triggers stops working although another sensor sees people; a bulb cut at the wall switch keeps "all lights off" out of reach the same way. So an Aggregate derives its Values without the members whose Device was **last reported** offline, as without a Detached one. The Device's own Values are untouched, the Aggregate's Availability still counts it, and its Commands are still relayed to it.

Last reported, not the effective Availability: that one turns unknown whenever the Bridge is offline, which would count a dead member again during every outage. A Device never reported offline, as all are when Oiko starts, counts.

Two exceptions keep a total or a state from being invented. A counter still counts an offline member, whose last total stands: a sum would otherwise drop, then rise again, and the History would read that as use. And while every member of an Aggregate is offline, it keeps its last Values, its Availability saying offline.

A member dropping out or coming back re-derives the Aggregate at once. A change it makes is a real change, timed when it happens, and may trigger Automations, except while the home is not yet known, when it is replayed state (ADR 0054).

## Considered Options

- **The effective Availability**: what a client sees, but a Bridge restart turns a dead member unknown, so counted: the Aggregate flips on, triggers its Automations, and flips off again on reconnecting.
- **Leaving out unknown members too**: every Bridge restart or outage would flip the Aggregates, and Oiko's start would leave out every Device not yet reported.
- **Counting an offline member as false**: wrong for "all" and for a door left open, and no meaning for a number.
- **Expiring a Value by its age**: a sensor reporting only on change is silent for days while working, so no age fits, and each type of Device would need its own.
- **A setting per Aggregate**: nobody wants an Aggregate stuck on a dead sensor, and Area Aggregates have no settings (ADR 0013).

## Consequences

- A door whose sensor dies no longer counts in an "any door open" Aggregate, even if the door is open.
- It is only as good as the Bridge's Availability: one that reports none, as zigbee2mqtt with its availability disabled, changes nothing, and one that takes hours to call a sleeping Device dead leaves its Value counted that long.
- After a restart, an Aggregate whose members are all offline has no Value if their offline reports arrived before their Values: Aggregate Values are not saved.
- A retained Value and its offline report may replay in either order: before the home is known, neither change fires anything. An offline report coming after that is a change like any other.
- A Command that only adjusts (a brightness, no state) still goes to the members whose own Value is on, an offline one included.
- An Aggregate bound as a Presence source, an Entrance door or a Sign of life reads these Values like any other.
- It changes what existing Aggregates say, so it ships in a minor release (ADR 0019).
