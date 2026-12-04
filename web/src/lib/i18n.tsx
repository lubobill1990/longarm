import { Fragment, useSyncExternalStore, type ReactNode } from 'react'
import { en, type Messages } from '../i18n/en'

// The public pages' languages (the front page, the sign-in page): English,
// built in, and the languages with the most people, each its own chunk
// loaded when chosen. The language comes from ?lang=, else the one picked
// before (localStorage), else the browser's; a missing message is
// English's.

export const LOCALES = [
  ['en', 'English'],
  ['zh-CN', '简体中文'],
  ['zh-TW', '繁體中文'],
  ['ja', '日本語'],
  ['ko', '한국어'],
  ['es', 'Español'],
  ['pt-BR', 'Português (Brasil)'],
  ['de', 'Deutsch'],
  ['fr', 'Français'],
  ['ru', 'Русский'],
] as const

export type Locale = (typeof LOCALES)[number][0]
export type MessageKey = keyof Messages

const loaders: Record<Exclude<Locale, 'en'>, () => Promise<{ default: Messages }>> = {
  'zh-CN': () => import('../i18n/zh-CN'),
  'zh-TW': () => import('../i18n/zh-TW'),
  ja: () => import('../i18n/ja'),
  ko: () => import('../i18n/ko'),
  es: () => import('../i18n/es'),
  'pt-BR': () => import('../i18n/pt-BR'),
  de: () => import('../i18n/de'),
  fr: () => import('../i18n/fr'),
  ru: () => import('../i18n/ru'),
}

const STORE_KEY = 'longarm.lang'

/** The supported locale for a BCP 47 tag ("zh-Hant-HK" -> zh-TW, "pt-PT" -> pt-BR), or undefined. */
export function matchLocale(tag: string | null | undefined): Locale | undefined {
  if (!tag) return undefined
  const t = tag.trim().toLowerCase().replace(/_/g, '-')
  const exact = LOCALES.find(([l]) => l.toLowerCase() === t)
  if (exact) return exact[0]
  const [lang] = t.split('-')
  if (lang === 'zh') return /(^|-)(hant|tw|hk|mo)(-|$)/.test(t) ? 'zh-TW' : 'zh-CN'
  if (lang === 'pt') return 'pt-BR'
  return LOCALES.find(([l]) => l.toLowerCase() === lang)?.[0]
}

/** The visitor's language: ?lang=, the one picked before, the browser's, English. */
export function detectLocale(): Locale {
  const q = matchLocale(new URLSearchParams(location.search).get('lang'))
  if (q) return q
  try {
    const s = matchLocale(localStorage.getItem(STORE_KEY))
    if (s) return s
  } catch {
    // no storage (privacy mode)
  }
  const langs = navigator.languages?.length ? navigator.languages : [navigator.language]
  for (const l of langs) {
    const m = matchLocale(l)
    if (m) return m
  }
  return 'en'
}

// ---- the store: the current locale and its messages, shared by every page

let state: { locale: Locale; messages: Messages } = { locale: 'en', messages: en }
const listeners = new Set<() => void>()
let wanted: Locale = 'en'

function publish(locale: Locale, messages: Messages) {
  state = { locale, messages }
  document.documentElement.lang = locale
  listeners.forEach((l) => l())
}

/** Switches the pages to locale (loading its messages); remember: the visitor picked it. */
export async function setLocale(locale: Locale, remember = false) {
  wanted = locale
  if (remember) {
    try {
      localStorage.setItem(STORE_KEY, locale)
    } catch {
      // no storage
    }
  }
  if (locale === 'en') {
    publish('en', en)
    return
  }
  try {
    const m = (await loaders[locale]()).default
    if (wanted === locale) publish(locale, m)
  } catch {
    if (wanted === locale) publish('en', en) // a chunk that failed to load: English
  }
}

let started = false
function start() {
  if (started) return
  started = true
  const l = detectLocale()
  if (l !== 'en') void setLocale(l)
}

function subscribe(fn: () => void) {
  listeners.add(fn)
  return () => listeners.delete(fn)
}

type Vars = Record<string, string | number>

function fill(s: string, vars?: Vars) {
  return vars ? s.replace(/\{(\w+)\}/g, (m, k: string) => (k in vars ? String(vars[k]) : m)) : s
}

/** The current locale and t(key, vars): its message (English's when missing), {name} filled in. */
export function useI18n() {
  start()
  const s = useSyncExternalStore(subscribe, () => state)
  const raw = (key: MessageKey) => s.messages[key] || en[key]
  const t = (key: MessageKey, vars?: Vars) => fill(raw(key), vars)
  return { locale: s.locale, t, raw, list: (items: string[]) => listFormat(s.locale, items) }
}

/** Chinese and Japanese put no spaces between words. */
export const wordSpace = (locale: Locale) => (/^(zh|ja)/.test(locale) ? '' : ' ')

/** "A, B or C" in the locale's words. */
function listFormat(locale: Locale, items: string[]) {
  try {
    return new Intl.ListFormat(locale, { type: 'disjunction' }).format(items)
  } catch {
    return items.join(', ')
  }
}

const TAG = /<(b|code|em)>(.*?)<\/\1>/g

/**
 * A message with <b>, <code> and <em> in it (no other markup, not nested),
 * {name} filled in inside the text only - a value never becomes markup.
 */
export function Rich({ k, vars }: { k: MessageKey; vars?: Record<string, ReactNode> }) {
  const msg = useI18n().raw(k)
  const out: ReactNode[] = []
  const text = (s: string, key: string) => {
    s.split(/(\{\w+\})/).forEach((part, i) => {
      const m = /^\{(\w+)\}$/.exec(part)
      out.push(<Fragment key={`${key}-${i}`}>{m && vars && m[1] in vars ? vars[m[1]] : part}</Fragment>)
    })
  }
  let last = 0
  let n = 0
  for (const m of msg.matchAll(TAG)) {
    text(msg.slice(last, m.index), `t${n}`)
    const Tag = m[1] as 'b' | 'code' | 'em'
    const inner: ReactNode[] = []
    const before = out.length
    text(m[2], `i${n}`)
    inner.push(...out.splice(before))
    out.push(<Tag key={`m${n}`}>{inner}</Tag>)
    last = (m.index ?? 0) + m[0].length
    n++
  }
  text(msg.slice(last), 'end')
  return <>{out}</>
}

/** The language menu: native names; the choice is remembered. */
export function LanguagePicker({ className }: { className?: string }) {
  const { locale, t } = useI18n()
  return (
    <select
      className={className}
      value={locale}
      aria-label={t('lang.label')}
      title={t('lang.label')}
      data-testid="lang-picker"
      onChange={(e) => void setLocale(e.target.value as Locale, true)}
    >
      {LOCALES.map(([l, name]) => (
        <option key={l} value={l} lang={l}>
          {name}
        </option>
      ))}
    </select>
  )
}
