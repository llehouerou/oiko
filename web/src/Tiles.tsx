// The Tiles of a Dashboard, drawn as dashboard.ts resolves them.

import { useState, type ReactNode } from 'react'
import { useAvailability } from './store'
import type { Fn } from './types'
import { titleIfTruncated } from './truncated'
import { titled } from './tiles'
import type { TargetTile } from './dashboard'
import { BarTile } from './BarTile'
import { CameraTile } from './CameraTile'
import { SensorTile } from './SensorTile'
import { FunctionControls, HealthBadge } from './Capabilities'
import { More, useLongPress } from './TileParts'
import { PresenceSheet } from './PresenceRow'

type TileProps = {
  tile: TargetTile
  compact?: boolean
  hideName?: boolean
  onOpen?: (back?: () => void) => void
}

// A Target's Tile. A Presence's ⋯ opens its sheet, for anyone, as its chip does.
export function Tile(props: TileProps) {
  const [sheet, setSheet] = useState(false)
  const { presence } = props.tile
  if (!presence) return <TileOf {...props} />
  return (
    <>
      <TileOf {...props} onOpen={() => setSheet(true)} more />
      {sheet && <PresenceSheet presence={presence} onClose={() => setSheet(false)} />}
    </>
  )
}

// A Target's Tile, as dashboard.ts resolves it, drawn as its shape says: a bar, a sensor's, or its
// Functions' controls. A lone Function shares the Tile's header; a Function's kind or key shows as
// a heading only where it adds something. Dimmed while its Device is detached or it is offline.
// Its name may be hidden: an Admin's ⋯, or a long press on its header, then opens its panel. With
// more, a bar's ⋯ opens that too, in place of its other controls.
function TileOf({ tile, compact, hideName = false, onOpen, more = false }: TileProps & { more?: boolean }) {
  const offline = useAvailability(tile.subject) === 'offline'
  const longPress = useLongPress(hideName && onOpen ? () => onOpen() : undefined) // a Tile of controls' header, its name hidden
  const { shape, name, fns } = tile
  const dimmed = tile.detached || offline
  const note = [tile.detached && 'detached', offline && 'offline'].filter(Boolean).join(' · ')
  const badges = tile.health.map((h) => <HealthBadge key={`${h.target}|${h.cap.key}`} {...h} />)
  if (shape.kind === 'bar')
    return (
      <BarTile
        name={name}
        icon={tile.icon}
        members={tile.members}
        note={note}
        badges={badges}
        target={shape.target}
        fn={shape.fn}
        toggle={shape.toggle}
        dimmed={dimmed}
        compact={compact}
        hideName={hideName}
        onSettings={onOpen}
        onMore={more ? onOpen : undefined}
      />
    )
  const props = { name, note, badges, dimmed, hideName, onOpen: onOpen && (() => onOpen()) }
  // offline, its note says so: its state would say it a second time
  if (shape.kind === 'camera') return <CameraTile {...props} target={shape.target} state={offline ? undefined : shape.state} />
  if (shape.kind !== 'controls') return <SensorTile {...props} shape={shape} />
  const header = (command?: ReactNode) => (
    <div className="min-w-0 select-none" {...longPress}>
      {hideName ? null : onOpen ? (
        <button onClick={() => onOpen()} onMouseEnter={titleIfTruncated} className="block max-w-full truncate text-left font-medium hover:underline">
          {name}
        </button>
      ) : (
        <p onMouseEnter={titleIfTruncated} className="truncate font-medium">
          {name}
        </p>
      )}
      <p className="flex items-center gap-2 text-xs text-neutral-500">
        <span>
          {[tile.summary, note].filter(Boolean).join(' · ')}
          {command}
        </span>
        {badges}
      </p>
    </div>
  )
  const heading = (fn: Fn) =>
    titled(fn)
      ? (command: ReactNode) => (
          <span className="text-sm text-neutral-400">
            {fn.capabilities.length === 1 ? fn.capabilities[0]?.label : fn.key}
            <span className="text-xs text-neutral-500">{command}</span>
          </span>
        )
      : undefined
  const [only] = fns
  return (
    <section className={`group/card relative space-y-3 rounded-xl bg-neutral-900 p-4 ${dimmed ? 'opacity-50' : ''}`}>
      {hideName && <More onOpen={onOpen && (() => onOpen())} />}
      {fns.length === 1 && only ? (
        <FunctionControls {...only} heading={header} offline={offline} />
      ) : (
        <>
          {header()}
          {fns.map((f) => (
            <FunctionControls key={f.target} {...f} heading={heading(f.fn)} offline={offline} />
          ))}
        </>
      )}
    </section>
  )
}
