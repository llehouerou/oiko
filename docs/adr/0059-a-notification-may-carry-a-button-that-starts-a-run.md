# A Notification may carry a button that starts a Run

An Automation may remind someone of something left to do, such as arming the alarm once every phone has left, and the reminder is most useful with the action under it. A notify Step may name a `button`; it then has a second output, `pressed`. The Notification goes to Telegram with an inline keyboard of that one button, and pressing it starts a new Run of the Automation from `pressed`: the trigger names the notify Step, with no Target and no Person, since a Telegram chat is not one. As with a Manual trigger, only an enabled Automation, neither broken nor runaway, runs; and no press runs before the home is known, when a condition would read no Value.

The button's callback data is derived from the ids of the Automation and the Step (a truncated SHA-256, within Telegram's 64 bytes), and resolved among the Documents' notify Steps that have a button. Nothing is stored: a press is understood after a restart, and one of a Step since edited away is refused.

Oiko reads presses by long polling `getUpdates`, for `callback_query` only, and only while an enabled Automation has a button, so that an installation whose bot another program reads is not disturbed. A press is accepted only if its message is in the configured chat, told apart by its numeric id; with an `@name` as the chat id, no button is sent. Everything else is ignored. The press is answered by how its Run ended. Oiko then removes the button from the message, unless the Run did nothing (no Command, no Notification), as when a condition stops it, so that it can be pressed again.

Telegram keeps an update up to a day and tells nothing of when a button was pressed. A press read after Oiko had not been reading for more than a minute, such as one made while it was stopped, is therefore not run: it is answered "press again", logged, and leaves the button in place. This also keeps a restart from running a press a second time, when Oiko stopped before confirming it.

## Considered Options

- **Text commands** ("/activate"): no keyboard to build, but a command language to design and parse, and any message of the chat becomes input.
- **A webhook**: no polling, but Telegram must reach Oiko, which need not be exposed to the internet, with an endpoint outside sign-in to defend.
- **Stored pending buttons**, one per Notification sent: could expire them and tie each to its Run, at the cost of a store to migrate (ADR 0019) and prune.
- **Polling always**: simpler, and presses of old messages would be answered even once no button exists, but it would take over the bot of every installation that only sends today.
- **A Step kind of its own** (a button trigger naming a notify Step): keeps notify's outputs fixed, but ties two Steps by reference where one edge says it.

## Consequences

- **Anyone in the configured chat can press.** Being a member of the chat makes nobody a Person of Oiko, and Oiko does not check who pressed.
- A button stays on its message until a press does something: an old reminder may be pressed days later. Automations guard themselves with conditions.
- Two people pressing at the same moment may each start a Run.
- The minute Oiko allows itself without reading does not count time the host is suspended.
- A bot with buttons can have no other reader and no webhook; Oiko logs the conflict and retries.
- A notify Step's outputs depend on its params, as a Code Step's do, and a Run's trigger kind may be `notify`, which a Code Step sees as `trigger.kind`.
