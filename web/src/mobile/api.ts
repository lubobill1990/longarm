// The phone core's API (internal/mobile): /mapi/... plus the daemon's
// session routes (api/sessions.ts) at the same paths. The page got the
// token as a cookie: plain same-origin requests.
import { get, post, put } from '../api/http'
import type { LongarmSession, StartSession } from '../api/sessions'
import type { NodeInfo } from '../api/types'

export interface MobileStatus {
  version?: string
  signedIn?: boolean
  user?: string
  hub?: string
  /** the selected hub's name (docs/multi-hub.md); "default" is the first one */
  hubName?: string
  /** how many hubs the phone has */
  hubs?: number
  /** another hub can be added (docs/multi-hub.md); false: this build has one hub (older cores: absent = yes) */
  multiHub?: boolean
  error?: string
}

/** One of the phone's hubs (GET /mapi/hubs). */
export interface MobileHub {
  name: string
  address?: string
  signedIn: boolean
  current: boolean
}

export interface SignInState {
  step?: string
  message?: string
  url?: string
  code?: string
  done?: boolean
  error?: string
}

const enc = encodeURIComponent
const sessions = (w: string) => `/local/longarm/v1/workers/${enc(w)}/sessions`

export const mobileApi = {
  status: () => get<MobileStatus>('/mapi/status'),
  /** hubName: which of the phone's hubs (a new one is added); "" the selected one */
  signIn: (hub: string, name: string, hubName = '') => post<SignInState>('/mapi/signin', { hub, name, hubName }),
  signInState: () => get<SignInState>('/mapi/signin'),
  /** the selected hub's sign-in; a hub other than default goes altogether */
  signOut: () => post('/mapi/signout'),
  hubs: () => get<{ hubs?: MobileHub[] }>('/mapi/hubs').then((r) => r.hubs ?? []),
  selectHub: (name: string) => post<{ hubs?: MobileHub[] }>('/mapi/hubs/select', { name }),
  /** the app's preferences, kept by the core (the page's storage isn't: a new port at every start) */
  prefs: () => get<Record<string, string>>('/mapi/prefs'),
  setPrefs: (p: Record<string, string>) => put<Record<string, string>>('/mapi/prefs', p),
  /** a file to the worker, below the home folder of the account its sessions run as: its path there */
  upload: async (worker: string, path: string, f: Blob): Promise<{ path: string; size: number }> => {
    // the bytes, read first: Android's WebView can't send a picked file (a content: URI) as a body itself
    const body = await f.arrayBuffer()
    const r = await fetch(`/mapi/upload?worker=${enc(worker)}&path=${enc(path)}`, { method: 'POST', body })
    if (!r.ok) throw new Error((await r.text()).trim() || r.statusText)
    return r.json()
  },
  /** the open desktop of the worker: a virtual display of w×h (physical pixels) shown, or (on false) taken away */
  /** the open desktop of the worker: locked (Windows refuses Win+L as pressed keys; the worker can "lock") */
  lockDesktop: (worker: string) => post(`/mapi/desktop/lock?worker=${enc(worker)}`, {}),
  virtualDisplay: (worker: string, on: boolean, width = 0, height = 0) => post(`/mapi/desktop/vdisplay?worker=${enc(worker)}`, { on, width, height }),
  machines: () => get<{ nodes?: NodeInfo[] }>('/mapi/machines').then((r) => r.nodes ?? []),
  sessions: (w: string) => get<{ sessions?: LongarmSession[] }>(sessions(w)).then((r) => r.sessions ?? []),
  start: (w: string, req: StartSession) => post<LongarmSession>(sessions(w), req),
  stop: (w: string, name: string) => post<LongarmSession>(`${sessions(w)}/${enc(name)}/stop`, {}),
  session: (w: string, name: string) => get<LongarmSession>(`${sessions(w)}/${enc(name)}`),
  /** the name the session shows ("": its name again) - kept by the worker */
  setTitle: (w: string, name: string, title: string) => post<LongarmSession>(`${sessions(w)}/${enc(name)}/title`, { title }),
}

/** The native side's actions (the LongarmCore plugin catches these URLs); "" when the app has none. */
export function nativeURL(action: string, worker: string): string {
  return `longarm-native://${action}?worker=${enc(worker)}`
}

/** Whether the app has the native desktop viewer (it says so in the page's URL: ?desktop=1). */
export function hasNativeDesktop(): boolean {
  const q = new URLSearchParams(location.search)
  if (q.get('desktop') === '1') sessionStorage.setItem('longarm.desktop', '1')
  return sessionStorage.getItem('longarm.desktop') === '1'
}

/** A file's name as the phone sends it: what it had, a time added (nothing there is overwritten), safe for every OS. */
export function sentName(name: string, now = new Date()): string {
  const safe = (name || 'file').replace(/[\\/:*?"<>|\x00-\x1f]/g, '_').slice(-80)
  const dot = safe.lastIndexOf('.')
  const p = (n: number) => String(n).padStart(2, '0')
  const t = `${now.getFullYear()}${p(now.getMonth() + 1)}${p(now.getDate())}-${p(now.getHours())}${p(now.getMinutes())}${p(now.getSeconds())}`
  return dot > 0 ? `${safe.slice(0, dot)}-${t}${safe.slice(dot)}` : `${safe}-${t}`
}
