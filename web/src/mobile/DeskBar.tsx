import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import {
  IconBack,
  IconChevron,
  IconDesktop,
  IconExit,
  IconImage,
  IconKeyboard,
  IconMore,
  IconPiP,
  IconPointer,
  IconRotate,
  IconShield,
  IconShowDesktop,
  IconTouch,
  IconUpload,
  IconWindows,
} from '../components/icons'
import { mobileApi, sentName } from './api'
import { KeyBar, type KeyBarApi, type KeyMode } from './KeyBar'
import { desktopKeys, type DeskInput } from './keys'

// The native desktop viewer's bar (docs/mobile.md): a web view of its own
// over the picture (#/desk/<worker>), so its keyboard is the terminal's
// (KeyBar: the phone's keyboard, the toolbar, the app's keyboard,
// compose). Four tabs - all windows, the desktop, the keyboard, actions -
// along the bottom, or a column on the right held sideways; the keyboard
// up, no tabs. Actions opens a panel over the picture (a sheet from the
// bottom, a drawer beside the column sideways; the picture doesn't move):
// big buttons (exit, rotate, switch screen, floating window, send file),
// touch or trackpad, then pages - picture (quality, resolution,
// bandwidth), screen (displays, four fingers), security (privacy, lock
// when leaving), the system's shortcuts by the worker's OS. Four fingers
// swiped sideways switch screens or workspaces, up all windows, down the
// desktop (the viewer sends the swipe). The bar is dark whatever the
// app's theme: it sits by the picture's black.
//
// It talks to the viewer by messages (post: WKScriptMessageHandler
// "longarmDesk" on iOS, the LongarmDesk JavaScript interface on Android);
// the viewer calls window.longarmDesk(state) with the touch mode and the
// desktop's settings (the core's DesktopInfo), and sizes the view to what
// is posted: its height along the bottom or its width as a column, of
// which `over` lies over the picture (the panel) rather than beside it.

export interface DeskInfo {
  displays?: { index: number; name: string; width: number; height: number }[]
  display?: number
  can?: string[]
  options?: Record<string, boolean>
  quality?: string
  level?: string
  presets?: [string, string][]
  /** the worker's OS (NodeInfo.os): windows, darwin, linux */
  os?: string
  /** the limits over the quality (the core's prefs deskHeight, deskKbps): lines, kbit/s; 0 none */
  maxHeight?: number
  maxKbps?: number
}

/** What the fingers do (Actions → Gestures): in each mode, then in both. */
const TOUCH_GESTURES: [string, string][] = [
  ['Tap', 'click there'],
  ['Drag', 'select, or drag what is under the finger'],
  ['Hold', 'right-click'],
]
const POINTER_GESTURES: [string, string][] = [
  ['Drag', 'move the pointer'],
  ['Tap', 'click where the pointer is'],
  ['Two-finger tap', 'right-click'],
  ['Hold, then drag', 'select, or drag'],
]
const COMMON_GESTURES: [string, string][] = [
  ['Pinch', 'zoom in and out'],
  ['Two fingers, zoomed in', 'move the view'],
  ['Two fingers side by side, up / down', 'scroll what is under the pointer (it stays)'],
  ['Three fingers', 'scroll, the same'],
  ['Four fingers sideways', 'switch screens or workspaces (Screen)'],
  ['Four fingers up', 'all windows'],
  ['Four fingers down', 'the desktop'],
]

/** The picture page's limits: the picture's lines at most, the stream's kbit/s at most (0: none). */
const HEIGHTS: [number, string][] = [[0, 'Full'], [1440, '1440p'], [1080, '1080p'], [720, '720p'], [540, '540p']]
const KBPS: [number, string][] = [[0, 'No limit'], [8000, '8 Mbit/s'], [4000, '4 Mbit/s'], [2000, '2 Mbit/s'], [1000, '1 Mbit/s'], [500, '500 kbit/s']]

export interface DeskState {
  mode?: 'trackpad' | 'touch'
  /** the phone is held sideways: the tabs go to a column on the right */
  landscape?: boolean
  info?: DeskInfo
  /** an event, not state: four fingers swiped sideways (1: to the left - the next; -1: back) */
  swipe?: number
  /** an event: four fingers swiped up (1: all windows) or down (-1: the desktop) */
  swipeUp?: number
  /** an event: a tap on the picture while the panel is open - it closes (the tap doesn't reach the computer) */
  closePanel?: boolean
}

type DeskMessage =
  | DeskInput
  | { t: 'ready' }
  | { t: 'height'; h: number; over: number }
  | { t: 'side'; w: number; over: number }
  | { t: 'mode' }
  | { t: 'quality'; preset: string }
  | { t: 'option'; name: string; on: boolean }
  | { t: 'display'; index: number }
  | { t: 'cad' }
  | { t: 'keyboard' }
  | { t: 'rotate' }
  | { t: 'pip' }
  | { t: 'note'; text: string }
  | { t: 'close' }

declare global {
  interface Window {
    longarmDesk?: (s: DeskState) => void
    /** Android's Back: true when the bar took it (a page back, the panel or the keyboard closed) */
    longarmDeskBack?: () => boolean
    LongarmDesk?: { post(json: string): void }
    webkit?: { messageHandlers?: Record<string, { postMessage(m: unknown): void }> }
  }
}

/** post: a message to the native viewer. */
export function post(m: DeskMessage) {
  const ios = window.webkit?.messageHandlers?.longarmDesk
  if (ios) ios.postMessage(m)
  else window.LongarmDesk?.post(JSON.stringify(m))
}

/** What the actions panel shows: its first page, or one of the pages it leads to. */
type Page = 'none' | 'actions' | 'picture' | 'screen' | 'security' | 'shortcuts'

export function DeskBar({ worker }: { worker: string }) {
  const [state, setState] = useState<DeskState>({})
  const [page, setPage] = useState<Page>('none')
  const [kb, setKb] = useState<KeyMode>('none')
  const ime = useRef<HTMLInputElement>(null)
  const api = useRef<KeyBarApi>(undefined)
  const root = useRef<HTMLDivElement>(null)
  const panel = useRef<HTMLDivElement>(null)
  const keys = useMemo(() => desktopKeys(post), [])

  // the page shows through to the picture
  useLayoutEffect(() => {
    document.documentElement.classList.add('m-desk-page')
    return () => document.documentElement.classList.remove('m-desk-page')
  }, [])
  const info = state.info ?? {}
  const os = info.os
  const osRef = useRef(os)
  osRef.current = os
  // the viewer's state, merged; it sends it again on ready
  useEffect(() => {
    window.longarmDesk = (s) => {
      if (s.swipe) return swipeRef.current(s.swipe)
      if (s.closePanel) return setPage('none')
      if (s.swipeUp) {
        // as a touchpad's four fingers: up all windows, down the desktop
        const k = s.swipeUp > 0 ? allWindowsKey(osRef.current) : desktopKey(osRef.current)
        post({ t: 'key', ...k })
        post({ t: 'note', text: s.swipeUp > 0 ? 'All windows' : 'The desktop (again: the windows back)' })
        return
      }
      setState((cur) => ({ ...cur, ...s, info: s.info ?? cur.info }))
    }
    post({ t: 'ready' })
    return () => {
      window.longarmDesk = undefined
    }
  }, [])
  // sideways (the keyboard down) the tabs are a column on the right, the
  // panel a drawer beside it; else both along the bottom. The viewer sizes
  // this view to it; the panel lies over the picture (over), the rest
  // takes its room
  const side = !!state.landscape && kb === 'none'
  const sideRef = useRef(side)
  sideRef.current = side
  useEffect(() => {
    const el = root.current
    if (!el) return
    const tell = () => {
      const r = el.getBoundingClientRect()
      const p = panel.current?.getBoundingClientRect()
      if (sideRef.current) post({ t: 'side', w: Math.ceil(r.width), over: Math.ceil(p?.width ?? 0) })
      else post({ t: 'height', h: Math.ceil(r.height), over: Math.ceil(p?.height ?? 0) })
    }
    const ro = new ResizeObserver(tell)
    ro.observe(el)
    if (panel.current) ro.observe(panel.current)
    tell()
    return () => ro.disconnect()
  }, [side, page === 'none'])
  // the sheet keeps its first page's height on the others (its top doesn't jump)
  const firstH = useRef(0)
  useLayoutEffect(() => {
    if (page === 'actions' && panel.current) firstH.current = panel.current.offsetHeight
  }, [page])
  // Android's Back: a page of the panel back, the panel closed, the keyboard down - else the viewer asks to leave
  const backRef = useRef<() => boolean>(() => false)
  backRef.current = () => {
    if (page !== 'none') {
      setPage(page === 'actions' ? 'none' : 'actions')
      return true
    }
    if (kb !== 'none') {
      api.current?.hide()
      return true
    }
    return false
  }
  useEffect(() => {
    window.longarmDeskBack = () => backRef.current()
    return () => {
      window.longarmDeskBack = undefined
    }
  }, [])
  const onMode = useCallback((m: KeyMode) => {
    setKb(m)
    if (m !== 'none') setPage('none')
    // Android's WebView doesn't raise the keyboard for a script's focus: the viewer does
    if (m === 'system') post({ t: 'keyboard' })
  }, [])
  // a setting shows at once; the desktop's Info confirms it
  const optimistic = (change: (i: DeskInfo) => DeskInfo) => setState((cur) => ({ ...cur, info: change(cur.info ?? {}) }))
  // four fingers swipe between screens (when there are several) or
  // workspaces (Win+Ctrl+arrow): the setting, kept by the core
  const [four, setFour] = useState<'screens' | 'workspaces'>('screens')
  useEffect(() => {
    mobileApi
      .prefs()
      .then((p) => p.fourFingers === 'workspaces' && setFour('workspaces'))
      .catch(() => {})
  }, [])
  const chooseFour = (v: 'screens' | 'workspaces') => {
    setFour(v)
    mobileApi.setPrefs({ fourFingers: v === 'screens' ? '' : v }).catch(() => {})
  }
  const showDisplay = (n: number) => {
    const ds = state.info?.displays ?? []
    optimistic((i) => ({ ...i, display: ds[n].index }))
    post({ t: 'display', index: ds[n].index })
    post({ t: 'note', text: `Screen ${n + 1} of ${ds.length}` })
  }
  const swipeRef = useRef<(dir: number) => void>(() => {})
  swipeRef.current = (dir) => {
    const ds = state.info?.displays ?? []
    if (four === 'screens' && ds.length > 1) {
      const at = Math.max(0, ds.findIndex((d) => d.index === state.info?.display))
      showDisplay((at + dir + ds.length) % ds.length)
      return
    }
    post({ t: 'key', key: dir > 0 ? 'right' : 'left', mods: 'ctrl,win' })
    post({ t: 'note', text: dir > 0 ? 'Next workspace' : 'Previous workspace' })
  }
  // Send file: from the phone to the computer's Downloads (a time added to
  // the name: nothing there is overwritten); notes over the picture say how it goes
  const fileInput = useRef<HTMLInputElement>(null)
  const sendFiles = async (files: FileList | null) => {
    const list = Array.from(files ?? [])
    for (const [i, f] of list.entries()) {
      post({ t: 'note', text: `Sending ${f.name}${list.length > 1 ? ` (${i + 1} of ${list.length})` : ''}…` })
      try {
        const r = await mobileApi.upload(worker, `Downloads/${sentName(f.name)}`, f)
        post({ t: 'note', text: `Saved to ${r.path}` })
      } catch (e) {
        post({ t: 'note', text: `${f.name} not sent: ${e instanceof Error ? e.message : String(e)}` })
      }
    }
  }
  const option = (name: string, on: boolean) => {
    optimistic((i) => ({ ...i, options: { ...i.options, [name]: on } }))
    post({ t: 'option', name, on })
  }
  const can = (x: string) => !!info.can?.includes(x)
  // a limit: kept by the core (prefs), which asks the open desktop for it at once
  const limit = (l: { maxHeight?: number; maxKbps?: number }) => {
    optimistic((i) => ({ ...i, ...l }))
    const p: Record<string, string> = {}
    if (l.maxHeight !== undefined) p.deskHeight = l.maxHeight ? String(l.maxHeight) : ''
    if (l.maxKbps !== undefined) p.deskKbps = l.maxKbps ? String(l.maxKbps) : ''
    mobileApi.setPrefs(p).catch(() => {})
  }
  // the resolution: the computer's own display, or a virtual one - this
  // phone's shape (its points ×2: the phone's pixels at 100 % make text
  // unreadable), turned with the phone when it follows; or a fixed size
  const [vd, setVd] = useState<string>('off')
  const [follow, setFollow] = useState(true)
  // what the worker reports - it answers every request with it, done or
  // failed: a virtual display on that this bar didn't add (an earlier
  // session's, taken over) shows as on, so it can be turned off; one gone
  // (off there, or it failed) shows as off. A choice waits for its answer.
  const vdOn = info.options?.virtual_display
  // a choice made: its time (0: none); it waits for "on" (turning one on
  // takes up to ~15 s, and the picture restarts on the way: reports of
  // "off" in between are not the answer), at most 20 s
  const vdPending = useRef(0)
  const [vdTick, setVdTick] = useState(0)
  useEffect(() => {
    if (vdOn === undefined) return
    if (vdPending.current) {
      if (vdOn || Date.now() - vdPending.current > 20000) vdPending.current = 0
      if (vdOn) return // on as asked (its size is the choice)
      if (vdPending.current) return
    }
    if (vdOn && vd === 'off') setVd('on')
    if (!vdOn && vd !== 'off') setVd('off')
    // every report, also one that says the same again (a failure after
    // the choice); eslint-disable-next-line react-hooks/exhaustive-deps
  }, [info.options, vdTick])
  const phoneSize = (landscape: boolean): [number, number] => {
    const long = Math.max(screen.width, screen.height) * 2
    const short = Math.min(screen.width, screen.height) * 2
    const even = (n: number) => Math.round(n / 2) * 2
    return landscape ? [even(long), even(short)] : [even(short), even(long)]
  }
  const chooseVd = (v: string, landscape = !!state.landscape) => {
    setVd(v)
    vdPending.current = v === 'off' ? 0 : Date.now()
    if (v !== 'off') setTimeout(() => setVdTick((t) => t + 1), 20500) // no answer: what the worker says
    const [w, h] = v === 'phone' ? phoneSize(landscape) : (v.split('x').map(Number) as [number, number])
    post({ t: 'note', text: v === 'off' ? "This computer's display" : `Adding a ${w}×${h} display… a few seconds` })
    mobileApi.virtualDisplay(worker, v !== 'off', w || 0, h || 0).catch((e) => post({ t: 'note', text: e instanceof Error ? e.message : String(e) }))
  }
  // turned with the phone: the virtual display turns too (the worker has both sizes: at once)
  const turned = useRef(state.landscape)
  useEffect(() => {
    if (turned.current === state.landscape) return
    turned.current = state.landscape
    if (vd === 'phone' && follow) chooseVd('phone', !!state.landscape)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [state.landscape])
  const touch = state.mode === 'touch'
  const [gestures, setGestures] = useState(false)
  const keyboardOn = kb !== 'none'
  const displays = info.displays ?? []
  const nameOf = (s: string) => s.charAt(0).toUpperCase() + s.slice(1)

  // a big button of the panel's first row: an icon over its name
  const tile = (label: string, icon: React.ReactNode, act: () => void, cls?: string) => (
    <button key={label} className={`m-tile${cls ? ' ' + cls : ''}`} onPointerDown={(e) => e.preventDefault()} onClick={act}>
      {icon}
      <span>{label}</span>
    </button>
  )
  // a row of a list: an icon, its name, what it's set to, a page it opens (or an action)
  const row = (label: string, icon: React.ReactNode, act: () => void, value?: React.ReactNode, opens = true) => (
    <button key={label} className="m-row" onPointerDown={(e) => e.preventDefault()} onClick={act}>
      <span className="m-row-icon">{icon}</span>
      <span className="m-row-label">{label}</span>
      {value !== undefined && <span className="m-row-value">{value}</span>}
      {opens && <IconChevron size={14} />}
    </button>
  )
  const head = (title: string) => (
    <div className="m-panel-head">
      <button className="m-icon small" aria-label="Back" onClick={() => setPage('actions')}>
        <IconBack size={16} />
      </button>
      <b>{title}</b>
      <span aria-hidden />
    </div>
  )
  const chips = <T,>(items: [T, string][], on: (v: T) => boolean, set: (v: T) => void) => (
    <div className="m-chips">
      {items.map(([v, label]) => (
        <button key={String(v)} className={`m-chip${on(v) ? ' on' : ''}`} onClick={() => set(v)}>
          {label}
        </button>
      ))}
    </div>
  )

  const quality = info.quality ? nameOf(info.quality) + (info.quality === 'auto' && info.level ? ` · ${info.level}` : '') : ''
  const pages: Record<Exclude<Page, 'none'>, () => React.ReactNode> = {
    actions: () => (
      <>
        <div className="m-tiles" role="toolbar" aria-label="Actions">
          {tile('Exit', <IconExit size={22} />, () => post({ t: 'close' }), 'danger')}
          {tile('Rotate', <IconRotate size={22} />, () => post({ t: 'rotate' }))}
          {displays.length > 1 && tile('Switch screen', <IconDesktop size={22} />, () => swipeRef.current(1))}
          {tile('Floating window', <IconPiP size={22} />, () => {
            setPage('none')
            post({ t: 'pip' })
          })}
          {tile('Send file', <IconUpload size={22} />, () => fileInput.current?.click())}
        </div>
        <div className="m-group">Control</div>
        <div className="m-seg" role="radiogroup" aria-label="Control">
          <button role="radio" aria-checked={touch} className={touch ? 'on' : ''} onClick={() => !touch && post({ t: 'mode' })}>
            <IconTouch size={16} /> Touch
          </button>
          <button role="radio" aria-checked={!touch} className={!touch ? 'on' : ''} onClick={() => touch && post({ t: 'mode' })}>
            <IconPointer size={16} /> Mouse pointer
          </button>
        </div>
        <div className="m-hint">{touch ? 'A tap clicks where you tap; drag to drag.' : 'Move the pointer as on a touchpad; a tap clicks where it is.'}</div>
        {/* what the fingers do: here, opened when wanted (not a long note over the picture) */}
        <div className="m-list">
          {row('Gestures', <IconTouch size={18} />, () => setGestures(!gestures), gestures ? 'hide' : touch ? 'Touch' : 'Mouse pointer', false)}
          {gestures && (
            <div className="m-gestures">
              {[...(touch ? TOUCH_GESTURES : POINTER_GESTURES), ...COMMON_GESTURES].map(([g, d]) => (
                <div key={g}>
                  <b>{g}</b>
                  <span>{d}</span>
                </div>
              ))}
            </div>
          )}
        </div>
        <div className="m-list">
          {row('Picture', <IconImage size={18} />, () => setPage('picture'), quality || (can('limits') ? undefined : 'update Longarm there'))}
          {row('Screen', <IconDesktop size={18} />, () => setPage('screen'), displays.length > 1 ? `${(displays.findIndex((d) => d.index === info.display) + 1) || 1} of ${displays.length}` : undefined)}
          {(can('privacy') || can('lock_on_leave') || can('screen_off')) && row('Security', <IconShield size={18} />, () => setPage('security'), info.options?.screen_off ? 'Screen off' : info.options?.privacy ? 'Privacy on' : undefined)}
        </div>
        <div className="m-list">{row('System shortcuts', <IconWindows size={18} />, () => setPage('shortcuts'), osName(os))}</div>
      </>
    ),
    picture: () => (
      <>
        {head('Picture')}
        {can('quality') && (info.presets?.length ?? 0) > 0 && (
          <div className="m-field">
            <div className="m-field-label">
              Quality{info.quality === 'auto' && info.level ? <span className="muted"> · now {info.level}</span> : null}
            </div>
            {chips(info.presets!.map(([name]) => [name, nameOf(name)] as [string, string]), (v) => info.quality === v, (v) => {
              optimistic((i) => ({ ...i, quality: v, level: '' }))
              post({ t: 'quality', preset: v })
            })}
          </div>
        )}
        {can('limits') ? (
          <>
            <div className="m-field">
              <div className="m-field-label">Stream size <span className="muted">· at most (the computer's resolution: Screen)</span></div>
              {chips(HEIGHTS, (v) => (info.maxHeight ?? 0) === v, (v) => limit({ maxHeight: v }))}
            </div>
            <div className="m-field">
              <div className="m-field-label">Bandwidth <span className="muted">· at most</span></div>
              {chips(KBPS, (v) => (info.maxKbps ?? 0) === v, (v) => limit({ maxKbps: v }))}
            </div>
          </>
        ) : (
          <div className="m-hint">{can('quality') ? 'Resolution and bandwidth limits' : 'Picture quality, resolution and bandwidth'}: once this computer has a newer Longarm.</div>
        )}
      </>
    ),
    screen: () => (
      <>
        {head('Screen')}
        {can('virtual_display') ? (
          <div className="m-field">
            <div className="m-field-label">
              Resolution <span className="muted">· a virtual display while you're connected</span>
            </div>
            {chips(
              [
                ['off', "This computer's"],
                ['phone', 'Fit this phone'],
                ['1280x720', '1280×720'],
                ['1920x1080', '1920×1080'],
                ['2560x1440', '2560×1440'],
              ],
              (v) => vd === v,
              (v) => chooseVd(v),
            )}
            {vd === 'on' && <div className="m-hint">A virtual display is on there (from an earlier session): "This computer's" removes it.</div>}
            {vd === 'phone' && <Toggle label="Turn with the phone" note="Held sideways, the display is too" on={follow} set={setFollow} />}
          </div>
        ) : (
          <div className="m-hint">Resolution: a virtual display needs the Longarm Desktop service on Windows 10 2004 or newer there.</div>
        )}
        {displays.length > 1 && (
          <div className="m-list">
            {displays.map((d, n) => row(`Screen ${n + 1}`, <IconDesktop size={18} />, () => showDisplay(n), `${d.width}×${d.height}${info.display === d.index ? ' · shown' : ''}`, false))}
          </div>
        )}
        <div className="m-field">
          <div className="m-field-label">
            Four fingers, swiped sideways
          </div>
          {displays.length > 1 ? (
            chips<'screens' | 'workspaces'>([['screens', 'Switch screens'], ['workspaces', 'Switch workspaces']], (v) => four === v, chooseFour)
          ) : (
            <div className="m-hint">One screen here: they switch workspaces.</div>
          )}
        </div>
        <div className="m-hint">Four fingers up: all windows. Down: the desktop.</div>
      </>
    ),
    security: () => (
      <>
        {head('Security')}
        <div className="m-list">
          {can('screen_off') && <Toggle label="Turn off its screen" note="Its monitors go to standby: nobody there sees the desktop or the pointer" on={!!info.options?.screen_off} set={(on) => option('screen_off', on)} />}
          {can('privacy') && <Toggle label="Privacy mode" note="The computer's own screen shows black" on={!!info.options?.privacy} set={(on) => option('privacy', on)} />}
          {can('lock_on_leave') && <Toggle label="Lock when I leave" note="The computer locks when this viewer disconnects" on={!!info.options?.lock_on_leave} set={(on) => option('lock_on_leave', on)} />}
        </div>
      </>
    ),
    shortcuts: () => (
      <>
        {head('System shortcuts')}
        <div className="m-list">
          {shortcutsFor(os).map((s) =>
            row(
              s.label,
              null,
              () => {
                // what closes or locks something asks first: the list is under a thumb
                if (s.danger && !confirm(`${s.label}? (${s.keys} on the computer)`)) return
                // Win+L as pressed keys does nothing (Windows refuses it): the worker locks
                // itself - an older one can't, which is said rather than pretending
                if (s.lock) {
                  if (!can('lock')) return post({ t: 'note', text: 'This computer needs a newer Longarm to lock from here' })
                  mobileApi
                    .lockDesktop(worker)
                    .then(() => post({ t: 'note', text: 'Locked' }))
                    .catch((e) => post({ t: 'note', text: e instanceof Error ? e.message : String(e) }))
                  return
                }
                if (s.cad) post({ t: 'cad' })
                else post({ t: 'key', key: s.key, mods: s.mods })
                post({ t: 'note', text: s.label })
              },
              <span className="m-sc-keys">{s.keys}</span>,
              false,
            ),
          )}
        </div>
      </>
    ),
  }

  const tabs = [
    ['All windows', <IconWindows size={22} />, false, () => {
      post({ t: 'key', ...allWindowsKey(os) })
      post({ t: 'note', text: 'All windows' })
    }],
    ['Desktop', <IconShowDesktop size={22} />, false, () => {
      post({ t: 'key', ...desktopKey(os) })
      post({ t: 'note', text: 'The desktop (again: the windows back)' })
    }],
    [
      'Keyboard',
      <IconKeyboard size={22} />,
      keyboardOn,
      () => {
        setPage('none')
        if (keyboardOn) api.current?.hide()
        else api.current?.show()
      },
    ],
    [
      'Actions',
      <IconMore size={22} />,
      page !== 'none',
      () => {
        if (page === 'none') api.current?.hide()
        setPage(page === 'none' ? 'actions' : 'none')
      },
    ],
  ] as const
  // sideways the column reads from the top: actions first
  const order = side ? [...tabs].reverse() : tabs

  return (
    <div className={`m-desk${side ? ' side' : ''}`} ref={root}>
      {page !== 'none' && (
        <div className="m-panel" ref={panel} style={side ? undefined : { maxHeight: Math.round(Math.max(screen.width, screen.height) * 0.55), minHeight: page === 'actions' ? undefined : firstH.current || undefined }}>
          {pages[page]()}
        </div>
      )}
      <input ref={fileInput} type="file" multiple hidden onChange={(e) => {
        void sendFiles(e.target.files)
        e.target.value = ''
      }} />
      {/* one place whatever the layout (a move would start it again); sideways it's bare, out of the way */}
      <KeyBar keys={keys} ime={ime} desktop api={api} onMode={onMode} />
      {/* the keyboard up: no tabs (its hide button brings them back) - room for the picture */}
      {!keyboardOn && (
        <nav className={`m-tabs${side ? ' side' : ''}`}>
          {order.map(([label, icon, on, act]) => (
            <button
              key={label}
              className={`m-tab${on ? ' on' : ''}`}
              onPointerDown={(e) => e.preventDefault()}
              onMouseDown={(e) => e.preventDefault()}
              onClick={act}
            >
              {icon}
              <span>{label}</span>
            </button>
          ))}
        </nav>
      )}
    </div>
  )
}

function Toggle({ label, note, on, set }: { label: string; note: string; on: boolean; set: (on: boolean) => void }) {
  return (
    <label className="m-toggle m-row">
      <span>
        <span>{label}</span>
        <span className="muted small">{note}</span>
      </span>
      <input type="checkbox" className="switch" checked={on} onChange={(e) => set(e.target.checked)} />
    </label>
  )
}

/** The OS's name, for the shortcuts' row. */
function osName(os?: string): string {
  return os === 'darwin' ? 'macOS' : os === 'linux' ? 'Linux' : 'Windows'
}

/** All windows: Task View (Win+Tab), Mission Control (Ctrl+↑) on a Mac, the overview (Super) on Linux. */
export function allWindowsKey(os?: string): { key: string; mods: string } {
  if (os === 'darwin') return { key: 'up', mods: 'ctrl' }
  if (os === 'linux') return { key: 'win', mods: '' }
  return { key: 'tab', mods: 'win' }
}

/** The desktop: Win+D (again: the windows back), F11 on a Mac, Super+D on Linux. */
export function desktopKey(os?: string): { key: string; mods: string } {
  if (os === 'darwin') return { key: 'f11', mods: '' }
  return { key: 'd', mods: 'win' }
}

interface SysShortcut {
  label: string
  /** how it reads: the keys */
  keys: string
  key: string
  mods: string
  /** Ctrl+Alt+Del: the secure attention sequence, not keys */
  cad?: boolean
  /** it closes or locks something: asked first */
  danger?: boolean
  /** the session's lock: the worker's (can "lock"), the keys where it can't */
  lock?: boolean
}

/**
 * shortcutsFor: the system shortcuts of the worker's OS (NodeInfo.os) - on
 * a Mac the Windows key is Command, Alt is Option (internal/screen
 * mackeys.go).
 */
export function shortcutsFor(os?: string): SysShortcut[] {
  const k = (label: string, keys: string, key: string, mods = '', danger = false): SysShortcut => ({ label, keys, key, mods, danger })
  if (os === 'darwin')
    return [
      k('Spotlight', '⌘ Space', 'space', 'win'),
      k('Switch app', '⌘ Tab', 'tab', 'win'),
      k('Mission Control', '⌃ ↑', 'up', 'ctrl'),
      k('Close window', '⌘ W', 'w', 'win', true),
      k('Quit app', '⌘ Q', 'q', 'win', true),
      k('Force quit', '⌥⌘ Esc', 'esc', 'alt,win'),
      k('Screenshot', '⇧⌘ 4', '4', 'shift,win'),
      k('Lock screen', '⌃⌘ Q', 'q', 'ctrl,win', true),
    ]
  if (os === 'linux')
    return [
      k('Activities', 'Super', 'win'),
      k('Switch window', 'Alt Tab', 'tab', 'alt'),
      k('Close window', 'Alt F4', 'f4', 'alt', true),
      k('Terminal', 'Ctrl Alt T', 't', 'ctrl,alt'),
      k('Lock screen', 'Super L', 'l', 'win', true),
    ]
  return [
    { label: 'Ctrl+Alt+Del', keys: 'Ctrl Alt Del', key: '', mods: '', cad: true },
    k('Task Manager', 'Ctrl ⇧ Esc', 'esc', 'ctrl,shift'),
    k('Switch window', 'Alt Tab', 'tab', 'alt'),
    k('Close window', 'Alt F4', 'f4', 'alt', true),
    k('Explorer', 'Win E', 'e', 'win'),
    k('Run', 'Win R', 'r', 'win'),
    k('Screenshot', 'Win ⇧ S', 's', 'shift,win'),
    { ...k('Lock', 'Win L', 'l', 'win', true), lock: true },
    k('Settings', 'Win I', 'i', 'win'),
  ]
}
