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
  machines: () => get<{ nodes?: NodeInfo[] }>('/mapi/machines').then((r) => r.nodes ?? []),
  sessions: (w: string) => get<{ sessions?: LongarmSession[] }>(sessions(w)).then((r) => r.sessions ?? []),
  start: (w: string, req: StartSession) => post<LongarmSession>(sessions(w), req),
  stop: (w: string, name: string) => post<LongarmSession>(`${sessions(w)}/${enc(name)}/stop`, {}),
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
