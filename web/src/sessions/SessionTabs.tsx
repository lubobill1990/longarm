import { useEffect, useRef, useState } from 'react'
import type { AgentSession } from '../api/sessions'
import { IconClose, IconTerminal } from '../components/icons'
import { useDismiss } from '../lib/dismiss'
import { AgentIcon, stateMark } from './SessionList'

/** A plain terminal: a Longarm session of a worker, not an agent's. */
export interface TermRef {
  worker: string
  session: string
  /** the name its users gave it (Sessions.SetTitle) */
  title?: string
  /** the directory its shell said last (OSC 9;9 / OSC 7) */
  cwd?: string
  /** when the session was created: one of the same name started again is another terminal (a new attach) */
  created?: string
  /** bumped when a session of the name was started again: its terminal attaches anew */
  gen?: number
}

/** A tab: an agent session (item) or a plain terminal (term). */
export type Tab = {
  /** the key the tab was opened with (stable while the list's keys change) */
  id: string
  /** new output or a waiting agent while in the background */
  badge?: boolean
  /** the hub it was opened on (the client's; a tray hub switch closes the tab) */
  hub?: string
} & ({ item: AgentSession; term?: undefined } | { term: TermRef; item?: undefined })

/** A terminal tab's id. */
export const termTabId = (t: Pick<TermRef, 'worker' | 'session'>) => `${t.worker}/session/${t.session}`

/** What a tab shows as its name. */
export function tabTitle(t: Tab): string {
  if (t.term) return t.term.title || t.term.session
  return t.item.title || t.item.session || t.item.id
}

/** The last part of a directory (C:\src\app, /home/me/app: app). */
export const baseName = (dir: string) => dir.replace(/[\\/]+$/, '').split(/[\\/]/).pop() ?? dir

/** The tab a shortcut goes to: Ctrl+Tab / Ctrl+Shift+Tab cycle, Ctrl+1..9 (9 = the last). */
export function shortcutTarget(e: Pick<KeyboardEvent, 'ctrlKey' | 'shiftKey' | 'key'>, ids: string[], active?: string): string | undefined {
  if (!e.ctrlKey || !ids.length) return undefined
  const i = active ? ids.indexOf(active) : -1
  if (e.key === 'Tab') return ids[(i + (e.shiftKey ? -1 : 1) + ids.length) % ids.length]
  if (/^[1-9]$/.test(e.key)) {
    const n = Number(e.key)
    return n === 9 ? ids[ids.length - 1] : ids[n - 1]
  }
  return undefined
}

/** ids with from moved to where to was (a tab dragged onto another). */
export function moveTab(ids: string[], from: string, to: string): string[] {
  const i = ids.indexOf(from)
  const j = ids.indexOf(to)
  if (i < 0 || j < 0 || i === j) return ids
  const out = ids.filter((x) => x !== from)
  out.splice(j, 0, from)
  return out
}

/** What the tab strip asks of the window. */
export interface TabActions {
  onSelect: (id: string) => void
  /** close these tabs (detach: the sessions keep running) */
  onClose: (ids: string[]) => void
  /** the tabs in this order (dragged) */
  onOrder: (ids: string[]) => void
  /** a terminal tab's name (its rename) */
  onRename?: (id: string) => void
  /** a terminal tab's text to the clipboard */
  onCopyText?: (id: string) => void
}

/**
 * One tab per open session or terminal; closing a tab detaches (the
 * session keeps running). Tabs are dragged to another place; a middle
 * click closes one; a right click has Rename, Copy text, Close, Close
 * others, Close to the right.
 */
export function SessionTabs({ tabs, active, ...a }: { tabs: Tab[]; active?: string } & TabActions) {
  const ref = useRef({ tabs, active, onSelect: a.onSelect })
  ref.current = { tabs, active, onSelect: a.onSelect }
  useEffect(() => {
    // capture: before the terminal (xterm.js) takes the keys
    const onKey = (e: KeyboardEvent) => {
      const { tabs, active, onSelect } = ref.current
      const to = shortcutTarget(e, tabs.map((t) => t.id), active)
      if (!to) return
      e.preventDefault()
      e.stopPropagation()
      onSelect(to)
    }
    window.addEventListener('keydown', onKey, true)
    return () => window.removeEventListener('keydown', onKey, true)
  }, [])
  const [drag, setDrag] = useState<string>()
  const [menu, setMenu] = useState<{ id: string; x: number; y: number }>()
  const menuRef = useDismiss<HTMLUListElement>(!!menu, () => setMenu(undefined))
  if (!tabs.length) return null
  const ids = tabs.map((t) => t.id)
  const menuTab = menu && tabs.find((t) => t.id === menu.id)
  const items: [string, () => void][] = menuTab
    ? [
        ...(menuTab.term && a.onRename ? [['Rename…', () => a.onRename!(menuTab.id)] as [string, () => void]] : []),
        ...(menuTab.term && a.onCopyText ? [['Copy all text', () => a.onCopyText!(menuTab.id)] as [string, () => void]] : []),
        ['Close', () => a.onClose([menuTab.id])],
        ['Close others', () => a.onClose(ids.filter((x) => x !== menuTab.id))],
        ['Close to the right', () => a.onClose(ids.slice(ids.indexOf(menuTab.id) + 1))],
      ]
    : []
  return (
    <div
      className="stabs"
      role="tablist"
      data-testid="session-tabs"
      // more tabs than room: the wheel scrolls them sideways
      onWheel={(e) => {
        if (e.deltaY && !e.deltaX) e.currentTarget.scrollLeft += e.deltaY
      }}
    >
      {tabs.map((t, i) => {
        const on = t.id === active
        const title = tabTitle(t)
        const where = t.term ? t.term.worker : t.item.worker
        const dir = t.term?.cwd ? baseName(t.term.cwd) : ''
        return (
          <div
            key={t.id}
            className={`stab ${on ? 'active' : ''} ${drag === t.id ? 'dragging' : ''}`}
            data-testid={`tab-${t.id}`}
            draggable
            onDragStart={(e) => {
              setDrag(t.id)
              e.dataTransfer.effectAllowed = 'move'
              e.dataTransfer.setData('text/x-longarm-tab', t.id)
            }}
            onDragOver={(e) => {
              if (!drag || drag === t.id) return
              e.preventDefault()
              a.onOrder(moveTab(ids, drag, t.id))
            }}
            onDrop={(e) => e.preventDefault()}
            onDragEnd={() => setDrag(undefined)}
            onAuxClick={(e) => e.button === 1 && a.onClose([t.id])}
            onContextMenu={(e) => {
              e.preventDefault()
              setMenu({ id: t.id, x: e.clientX, y: e.clientY })
            }}
          >
            <button
              role="tab"
              className="stab-main"
              aria-selected={on}
              title={`${where}: ${title}${t.term?.cwd ? `\n${t.term.cwd}` : ''}${i < 9 ? `\n(Ctrl+${i + 1})` : ''}`}
              onClick={() => a.onSelect(t.id)}
            >
              {t.term ? (
                <IconTerminal size={14} aria-hidden="true" />
              ) : (
                <>
                  <span className={`sdot ${stateMark(t.item).cls}`} aria-hidden="true">
                    {stateMark(t.item).mark}
                  </span>
                  <AgentIcon agent={t.item.agent} />
                </>
              )}
              <span className="stab-title">{title}</span>
              {dir && !title.includes(dir) && <span className="stab-dir muted">{dir}</span>}
              {t.badge && !on && <span className="stab-badge" data-testid="tab-badge" aria-label="new activity" />}
            </button>
            <button className="stab-close icon-btn" aria-label={`close ${title}`} title="close (detaches; the session keeps running)" onClick={() => a.onClose([t.id])}>
              <IconClose size={12} />
            </button>
          </div>
        )
      })}
      {menu && menuTab && (
        <div className="ctx-backdrop" onMouseDown={() => setMenu(undefined)} onContextMenu={(e) => e.preventDefault()}>
          <ul ref={menuRef} className="ctx-menu" role="menu" data-testid="tab-menu" style={{ left: menu.x, top: menu.y }} onMouseDown={(e) => e.stopPropagation()}>
            {items.map(([label, run]) => (
              <li key={label} role="menuitem">
                <button
                  disabled={label === 'Close others' ? ids.length < 2 : label === 'Close to the right' ? ids.indexOf(menuTab.id) === ids.length - 1 : false}
                  onClick={() => {
                    setMenu(undefined)
                    run()
                  }}
                >
                  {label}
                </button>
              </li>
            ))}
          </ul>
        </div>
      )}
    </div>
  )
}
