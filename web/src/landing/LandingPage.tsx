import { useEffect, useRef, useState, type ReactNode } from 'react'
import { hubApi, type AuthProvider } from '../api/hub'
import type { LatestRelease, Me } from '../api/types'
import { docsURL, feedbackURL, filmURL, repoURL } from '../lib/feedback'
import { LanguagePicker, Rich, useI18n, wordSpace, type MessageKey } from '../lib/i18n'
import { msiFile } from '../lib/release'
import { Link } from '../lib/router'
import { installLines } from '../panel/GetPage'
import cool from './img/cool.webp'
import poster from './img/film-poster.webp'
import hero from './img/hero.webp'
import melting from './img/melting.webp'
import sleep from './img/sleep.webp'
import wave from './img/wave.webp'
import mascot from './img/mascot.webp'
import './landing.css'

// The hub's front page: what Longarm is, how to install it on this hub,
// and (top right) the visitor's sign-in state with the way into their hub.
// Public: it only reads /api/me (401 = signed out), /auth/info and
// /releases/latest.json. Its words are in i18n/en.ts and the translations
// next to it (lib/i18n.tsx); commands and machine names stay as they are.

const docs = (repo: string) => docsURL(repo)
// the promo film (marketing/promo-video), a release asset of the hub's
// repository (filmURL): too big for the bundle every hub, tray and MSI
// carries; loaded only when played. No repository: no film.

const reducedMotion = () => typeof matchMedia === 'function' && matchMedia('(prefers-reduced-motion: reduce)').matches

/** Adds "in" to the element once it scrolls into view (at once without IntersectionObserver). */
function useInView<T extends Element>(threshold = 0.25) {
  const ref = useRef<T>(null)
  const [inView, setInView] = useState(false)
  useEffect(() => {
    const el = ref.current
    if (!el || typeof IntersectionObserver === 'undefined') {
      setInView(true)
      return
    }
    const io = new IntersectionObserver(
      ([e]) => {
        if (e.isIntersecting) {
          setInView(true)
          io.disconnect()
        }
      },
      { threshold },
    )
    io.observe(el)
    return () => io.disconnect()
  }, [threshold])
  return [ref, inView] as const
}

function Reveal({ children, className = '', delay = 0, as: Tag = 'div' }: { children: ReactNode; className?: string; delay?: number; as?: 'div' | 'section' | 'li' }) {
  const [ref, inView] = useInView<HTMLDivElement>(0.15)
  return (
    <Tag ref={ref as never} className={`rv ${inView ? 'in' : ''} ${className}`} style={{ transitionDelay: `${delay}ms` }}>
      {children}
    </Tag>
  )
}

/** A counter that advances every `ms` while `on`. */
function useTicker(ms: number, on = true) {
  const [n, setN] = useState(0)
  useEffect(() => {
    if (!on || reducedMotion()) return
    const t = setInterval(() => setN((x) => x + 1), ms)
    return () => clearInterval(t)
  }, [ms, on])
  return n
}

function CopyLine({ text, testId }: { text: string; testId?: string }) {
  const { t } = useI18n()
  const [copied, setCopied] = useState(false)
  return (
    <div className="lp-copy" data-testid={testId}>
      <code>{text}</code>
      <button
        type="button"
        onClick={() => {
          navigator.clipboard?.writeText(text).then(
            () => {
              setCopied(true)
              setTimeout(() => setCopied(false), 1400)
            },
            () => {},
          )
        }}
      >
        {copied ? t('common.copied') : t('common.copy')}
      </button>
    </div>
  )
}

// ---- top bar -------------------------------------------------------------

function AuthCorner({ me, hubHome }: { me: Me | null | undefined; hubHome: string }) {
  const { t } = useI18n()
  if (me === undefined) return <span className="lp-auth-skel" aria-hidden="true" />
  if (me === null) {
    return (
      <div className="lp-auth" data-testid="landing-signed-out">
        <Link to="/login" className="lp-btn ghost sm">
          {t('auth.signIn')}
        </Link>
        <a href="#start" className="lp-btn primary sm lp-wide-only">
          {t('auth.getStarted')}
        </a>
      </div>
    )
  }
  return (
    <div className="lp-auth" data-testid="landing-signed-in">
      <span className="lp-who" title={t('auth.signedInTo', { hub: me.hub })}>
        <span className="lp-avatar">{(me.user || '?').slice(0, 1).toUpperCase()}</span>
        <span className="lp-who-name">{me.user}</span>
        <span className="lp-dot" aria-label={t('auth.signedIn')} />
      </span>
      <Link to={hubHome} className="lp-btn primary sm">
        {t('auth.openHub')}
      </Link>
    </div>
  )
}

function TopBar({ me, hubHome }: { me: Me | null | undefined; hubHome: string }) {
  const { t } = useI18n()
  const [scrolled, setScrolled] = useState(false)
  useEffect(() => {
    const on = () => setScrolled(window.scrollY > 8)
    on()
    window.addEventListener('scroll', on, { passive: true })
    return () => window.removeEventListener('scroll', on)
  }, [])
  return (
    <header className={`lp-top ${scrolled ? 'scrolled' : ''}`}>
      <a href="#top" className="lp-logo">
        <img src={mascot} alt="" width={34} height={34} />
        <span>Longarm</span>
      </a>
      <nav className="lp-nav">
        <a href="#film">{t('nav.film')}</a>
        <a href="#how">{t('nav.how')}</a>
        <a href="#agents">{t('nav.agents')}</a>
        <a href="#features">{t('nav.features')}</a>
        <a href="#start">{t('nav.install')}</a>
      </nav>
      <LanguagePicker className="lp-lang" />
      <AuthCorner me={me} hubHome={hubHome} />
    </header>
  )
}

// ---- hero ----------------------------------------------------------------

const DISPATCH: { cmd: string; worker: string; note: MessageKey; vars?: Record<string, number>; tint: string }[] = [
  { cmd: 'pnpm test', worker: 'devbox-01', note: 'hero.noteFree', vars: { gb: 31 }, tint: 'green' },
  { cmd: 'cargo build --release', worker: 'tower-32c', note: 'hero.noteCores', vars: { n: 32 }, tint: 'orange' },
  { cmd: 'claude -p "fix the flaky test"', worker: 'cloud-vm', note: 'hero.noteWorktree', tint: 'purple' },
  { cmd: 'go test ./...', worker: 'old-thinkpad', note: 'hero.noteIdle', tint: 'sky' },
  { cmd: 'npx playwright test', worker: 'devbox-02', note: 'hero.noteFree', vars: { gb: 18 }, tint: 'green' },
]

function Hero({ me, hubHome, film }: { me: Me | null | undefined; hubHome: string; film: boolean }) {
  const { t, locale } = useI18n()
  const sp = wordSpace(locale)
  const tick = useTicker(2200)
  const shown = [0, 1, 2].map((i) => DISPATCH[(tick + i) % DISPATCH.length])
  return (
    <section className="lp-hero" id="top">
      <div className="lp-hero-copy">
        <p className="lp-eyebrow load" style={{ animationDelay: '60ms' }}>
          <span className="lp-pulse" /> {t('hero.eyebrow')}
        </p>
        <h1 className="load" style={{ animationDelay: '140ms' }}>
          {t('hero.titleBefore')}
          {sp}
          {/* the final punctuation never wraps away from the arm (a lone "。" on a line of its own) */}
          <span className="lp-nowrap">
            <span className="lp-longarm">
              <span className="lp-stretch">{t('hero.titleLong')}</span>
              {sp}
              {t('hero.titleArm')}
              <svg viewBox="0 0 300 40" preserveAspectRatio="none" aria-hidden="true">
                <path d="M4 26 C 60 6, 120 38, 180 20 S 270 8, 296 22" />
              </svg>
            </span>
            {t('hero.titleAfter')}
          </span>
        </h1>
        <p className="lp-lede load" style={{ animationDelay: '240ms' }}>
          <Rich k="hero.lede" />
        </p>
        <div className="lp-cta load" style={{ animationDelay: '340ms' }}>
          <a href="#start" className="lp-btn primary lg">
            {t('hero.install')}
          </a>
          {me ? (
            <Link to={hubHome} className="lp-btn ghost lg">
              {t('hero.openHub')}
            </Link>
          ) : film && (
            <a
              href="#film"
              className="lp-btn ghost lg"
              data-testid="hero-film"
              onClick={(e) => {
                e.preventDefault()
                playFilm()
              }}
            >
              {t('hero.watchFilm')}
            </a>
          )}
        </div>
        <ul className="lp-hero-facts load" style={{ animationDelay: '440ms' }}>
          <li>{t('hero.factOS')}</li>
          <li>{t('hero.factNAT')}</li>
          <li>{t('hero.factTLS')}</li>
        </ul>
      </div>
      <div className="lp-hero-art load" style={{ animationDelay: '200ms' }}>
        <img src={hero} alt={t('hero.artAlt')} />
        <ul className="lp-dispatch" aria-label={t('hero.dispatchLabel')}>
          {shown.map((j, i) => (
            <li key={`${tick}-${i}`} className={`lp-job t-${j.tint}`} style={{ animationDelay: `${i * 90}ms` }}>
              <span className="lp-job-cmd">
                <span className="faint">$</span> longarm run -- {j.cmd}
              </span>
              <span className="lp-job-to">
                → <b>{j.worker}</b> <span className="faint">· {t(j.note, j.vars)}</span>
              </span>
              <span className="lp-job-bar">
                <i style={{ animationDuration: `${1.6 + i * 0.5}s` }} />
              </span>
            </li>
          ))}
        </ul>
      </div>
    </section>
  )
}

// ---- before / after ------------------------------------------------------

function Meter({ label, value, unit, hot }: { label: string; value: number; unit: string; hot?: boolean }) {
  return (
    <div className={`lp-meter ${hot ? 'hot' : ''}`}>
      <span className="lp-meter-l">{label}</span>
      <span className="lp-meter-track">
        <i style={{ width: `${Math.min(100, value)}%` }} />
      </span>
      <span className="lp-meter-v">
        {value}
        {unit}
      </span>
    </div>
  )
}

// ---- the film ---------------------------------------------------------------

/** The hero's "Watch the film": scroll to it and play (in the click, so with sound). */
const PLAY_FILM = 'lp-play-film'
function playFilm() {
  window.dispatchEvent(new Event(PLAY_FILM))
  document.getElementById('film')?.scrollIntoView?.({ behavior: reducedMotion() ? 'auto' : 'smooth', block: 'center' })
}

function Film({ src }: { src: string }) {
  const { t } = useI18n()
  const video = useRef<HTMLVideoElement>(null)
  const [started, setStarted] = useState(false)
  useEffect(() => {
    const play = () => {
      setStarted(true)
      video.current?.play()?.catch(() => {})
    }
    window.addEventListener(PLAY_FILM, play)
    return () => window.removeEventListener(PLAY_FILM, play)
  }, [])
  if (!src) return null
  return (
    <section className="lp-sec lp-film" id="film">
      <Reveal className="lp-sec-head center">
        <p className="lp-kicker">{t('film.kicker')}</p>
        <h2>{t('film.title')}</h2>
      </Reveal>
      <Reveal className={`lp-player ${started ? 'playing' : ''}`}>
        <video
          ref={video}
          src={src}
          poster={poster}
          preload="none"
          playsInline
          controls={started}
          onPlay={() => setStarted(true)}
          data-testid="landing-film"
        />
        {!started && (
          <button
            type="button"
            className="lp-play"
            aria-label={t('film.play')}
            onClick={playFilm}
          >
            <span className="lp-play-i">▶</span>
            <span className="lp-play-t">{t('film.watch')}</span>
          </button>
        )}
      </Reveal>
    </section>
  )
}

function BeforeAfter() {
  const { t } = useI18n()
  const [ref, inView] = useInView<HTMLDivElement>(0.35)
  const [manual, setManual] = useState<boolean>()
  const auto = useTicker(3800, inView && manual === undefined)
  const after = manual ?? auto % 2 === 1
  return (
    <section className="lp-sec lp-ba" ref={ref}>
      <Reveal className="lp-sec-head">
        <p className="lp-kicker">{t('ba.kicker')}</p>
        <h2>{t('ba.title')}</h2>
        <p className="lp-sub">
          <Rich k="ba.sub" />
        </p>
      </Reveal>
      <Reveal className={`lp-ba-card ${after ? 'after' : 'before'}`}>
        <div className="lp-switch" role="radiogroup" aria-label={t('ba.compare')}>
          <button role="radio" aria-checked={!after} className={!after ? 'on' : ''} onClick={() => setManual(false)}>
            {t('ba.without')}
          </button>
          <button role="radio" aria-checked={after} className={after ? 'on' : ''} onClick={() => setManual(true)}>
            {t('ba.with')}
          </button>
          <span className="lp-switch-knob" />
        </div>
        <div className="lp-ba-body">
          <div className="lp-ba-art">
            <img src={melting} alt={t('ba.altHot')} className={after ? 'gone' : ''} />
            <img src={cool} alt={t('ba.altCool')} className={after ? '' : 'gone'} />
          </div>
          <div className="lp-ba-stats">
            <h3>{t('ba.laptop')}</h3>
            <Meter label={t('ba.cpu')} value={after ? 7 : 100} unit="%" hot={!after} />
            <Meter label={t('ba.memory')} value={after ? 38 : 97} unit="%" hot={!after} />
            <Meter label={t('ba.fan')} value={after ? 12 : 100} unit="%" hot={!after} />
            <h3>{t('ba.others')}</h3>
            <div className="lp-workers">
              {['tower-32c', 'devbox-01', 'cloud-vm', 'old-thinkpad'].map((w, i) => (
                <span key={w} className={`lp-worker ${after ? 'busy' : ''}`} style={{ transitionDelay: `${i * 80}ms` }}>
                  <i />
                  {w}
                  <em>{after ? ['cargo build', 'pnpm test', 'claude -p', 'go test'][i] : t('ba.idle')}</em>
                </span>
              ))}
            </div>
          </div>
        </div>
      </Reveal>
    </section>
  )
}

// ---- how it works ----------------------------------------------------------

const TERM: { t: string; cls?: string; pause?: number }[] = [
  { t: '$ longarm run --repo . -- pnpm test', cls: 'cmd', pause: 500 },
  { t: 'placed on tower-32c (31.2 GB free, 4% CPU) · worktree of 3f9c2e1 + your changes', cls: 'dim' },
  { t: 'job 01KQ7Z3M started', cls: 'dim', pause: 400 },
  { t: ' ✓ packages/core   412 tests   6.1s', cls: 'ok' },
  { t: ' ✓ packages/web    268 tests   9.4s', cls: 'ok' },
  { t: ' ✓ packages/cli     97 tests   3.2s', cls: 'ok', pause: 300 },
  { t: 'Test Files  64 passed · Tests 777 passed', cls: 'ok' },
  { t: 'exit 0 · 18.7s on tower-32c · your laptop: 6% CPU', cls: 'win' },
]

function Terminal({ lines = TERM, title = 'longarm' }: { lines?: typeof TERM; title?: string }) {
  const [ref, inView] = useInView<HTMLDivElement>(0.4)
  const [n, setN] = useState(0) // lines shown
  const [chars, setChars] = useState(0) // of the first (typed) line
  useEffect(() => {
    if (!inView) return
    if (reducedMotion()) {
      setChars(lines[0].t.length)
      setN(lines.length)
      return
    }
    let alive = true
    const timers: ReturnType<typeof setTimeout>[] = []
    const later = (fn: () => void, ms: number) => timers.push(setTimeout(() => alive && fn(), ms))
    const run = () => {
      setN(0)
      setChars(0)
      let t = 300
      for (let c = 1; c <= lines[0].t.length; c++) later(() => setChars(c), (t += 38))
      t += lines[0].pause ?? 300
      for (let i = 1; i <= lines.length; i++) {
        later(() => setN(i), t)
        t += 260 + (lines[i - 1].pause ?? 0)
      }
      later(run, t + 3800)
    }
    run()
    return () => {
      alive = false
      timers.forEach(clearTimeout)
    }
  }, [inView, lines])
  return (
    <div className="lp-term" ref={ref}>
      <div className="lp-term-bar">
        <i />
        <i />
        <i />
        <span>{title}</span>
      </div>
      <pre>
        <span className="cmd">
          {lines[0].t.slice(0, chars)}
          {n === 0 && <span className="lp-caret" />}
        </span>
        {lines.slice(1, n).map((l, i) => (
          <span key={i} className={`ln ${l.cls ?? ''}`}>
            {'\n'}
            {l.t}
          </span>
        ))}
      </pre>
    </div>
  )
}

function Installer() {
  const { t } = useI18n()
  const step = useTicker(1100)
  const s = step % 7 // 0-1 choose, 2-4 installing, 5-6 done
  return (
    <div className={`lp-msi s${Math.min(s, 5)}`} aria-hidden="true">
      <div className="lp-msi-bar">
        <img src={mascot} alt="" width={18} height={18} /> {t('msi.title')}
      </div>
      <div className="lp-msi-body">
        <label className="on">
          <i /> {t('msi.default')}
        </label>
        <label>
          <i /> {t('msi.custom')}
        </label>
        <div className="lp-msi-roles">
          <span className="on">{t('msi.send')}</span>
          <span className={s >= 1 ? 'on' : ''}>{t('msi.run')}</span>
        </div>
        <div className="lp-msi-prog">
          <i />
        </div>
        <div className="lp-msi-foot">
          <span className="faint small">{s < 2 ? t('msi.ready') : s < 5 ? t('msi.installing') : t('msi.done')}</span>
          <span className="lp-msi-btn">{s < 2 ? t('msi.install') : s < 5 ? '…' : t('msi.finish')}</span>
        </div>
      </div>
      <div className="lp-os">
        <span>Windows</span>
        <span>macOS</span>
        <span>Linux</span>
        <span>Dev Box</span>
      </div>
    </div>
  )
}

function SignInCode() {
  const { t } = useI18n()
  const step = useTicker(1500)
  const s = step % 4 // 0 code, 1 typing, 2 approved, 3 approved
  return (
    <div className="lp-code-card">
      <div className="lp-code-row">
        <span className="faint small">{t('code.tray')}</span>
        <span className="lp-code">BCDF-GHJK</span>
      </div>
      <div className={`lp-code-browser s${s}`}>
        <span className="faint small">
          {t('code.browser')} · {location.host}/link
        </span>
        <span className="lp-code-input">{s === 0 ? '' : 'BCDF-GHJK'}</span>
        <span className="lp-code-ok">{s >= 2 ? t('code.approved') : t('code.approve')}</span>
      </div>
    </div>
  )
}

function HowItWorks() {
  const { t } = useI18n()
  return (
    <section className="lp-sec lp-how" id="how">
      <Reveal className="lp-sec-head">
        <p className="lp-kicker">{t('how.kicker')}</p>
        <h2>{t('how.title')}</h2>
      </Reveal>
      <ol className="lp-steps">
        <Reveal as="li" className="lp-step" delay={0}>
          <span className="lp-step-n">1</span>
          <h3>{t('how.s1.title')}</h3>
          <p>{t('how.s1.text')}</p>
          <Installer />
        </Reveal>
        <Reveal as="li" className="lp-step" delay={120}>
          <span className="lp-step-n">2</span>
          <h3>{t('how.s2.title')}</h3>
          <p>{t('how.s2.text')}</p>
          <SignInCode />
        </Reveal>
        <Reveal as="li" className="lp-step wide" delay={240}>
          <span className="lp-step-n">3</span>
          <h3>{t('how.s3.title')}</h3>
          <p>{t('how.s3.text')}</p>
          <Terminal />
        </Reveal>
      </ol>
    </section>
  )
}

// ---- for agents ------------------------------------------------------------

// tool lines are commands (as they are); the others are words (message keys)
const CHAT: { who: 'you' | 'agent' | 'tool'; text: string }[] = [
  { who: 'you', text: 'agents.chatYou1' },
  { who: 'tool', text: 'longarm run --repo . --type test -- pnpm test   → tower-32c' },
  { who: 'agent', text: 'agents.chatAgent1' },
  { who: 'tool', text: 'longarm run --steerable --repo . -- claude "fix packages/web"   ×3' },
  { who: 'agent', text: 'agents.chatAgent2' },
]

const FANOUT = [
  { w: 'tower-32c', task: 'fix packages/web', d: 5.2 },
  { w: 'devbox-01', task: 'fix packages/cli', d: 6.8 },
  { w: 'cloud-vm', task: 'fix packages/core', d: 4.4 },
  { w: 'devbox-02', task: 'e2e: chromium', d: 7.6 },
  { w: 'old-thinkpad', task: 'lint + typecheck', d: 3.6 },
]

function AgentChat() {
  const { t } = useI18n()
  const [ref, inView] = useInView<HTMLDivElement>(0.35)
  const n = useTicker(1300, inView)
  const shown = reducedMotion() ? CHAT.length : Math.min(CHAT.length, (n % (CHAT.length + 3)) + 1)
  return (
    <div className="lp-chat" ref={ref}>
      <div className="lp-chat-head">
        <span className="lp-chat-logo">✳</span> Claude Code <span className="faint">· longarm skill</span>
      </div>
      {CHAT.map((m, i) => (
        // every message keeps its place (hidden until shown): the chat's height never changes,
        // so what's below doesn't jump; a new key replays the pop when it shows.
        // lp-from-*: the panel's styles.css already has an .agent
        <div key={`${i}-${i < shown}`} className={`lp-msg lp-from-${m.who}${i < shown ? '' : ' lp-pending'}`}>
          {m.who === 'tool' ? (
            <>
              <span className="lp-tool-tag">Bash</span> <code>{m.text}</code>
            </>
          ) : (
            t(m.text as MessageKey)
          )}
          {i === shown && <div className="lp-typing" aria-hidden="true"><i /><i /><i /></div>}
        </div>
      ))}
    </div>
  )
}

function Agents() {
  const { t } = useI18n()
  return (
    <section className="lp-dark" id="agents">
      <div className="lp-dark-grid" aria-hidden="true" />
      <div className="lp-sec">
        <Reveal className="lp-sec-head">
          <p className="lp-kicker">{t('agents.kicker')}</p>
          <h2>{t('agents.title')}</h2>
          <p className="lp-sub">
            <Rich k="agents.sub" />
          </p>
        </Reveal>
        <div className="lp-agents">
          <Reveal>
            <AgentChat />
          </Reveal>
          <Reveal delay={150} className="lp-fanout">
            <h3>{t('agents.fanTitle')}</h3>
            <p className="faint">{t('agents.fanText')}</p>
            <ul>
              {FANOUT.map((f) => (
                <li key={f.w}>
                  <span className="lp-fan-w">{f.w}</span>
                  <span className="lp-fan-t">{f.task}</span>
                  <span className="lp-fan-bar">
                    <i style={{ animationDuration: `${f.d}s` }} />
                  </span>
                </li>
              ))}
            </ul>
          </Reveal>
        </div>
        <div className="lp-agent-cards">
          {(
            [
              ['🧠', 'agents.skillTitle', 'agents.skillText', 'longarm skill install'],
              ['🔌', 'agents.mcpTitle', 'agents.mcpText', 'claude mcp add longarm -- longarm mcp'],
              ['🕹️', 'agents.steerTitle', 'agents.steerText', 'longarm run --steerable -- claude "fix it"'],
              ['🚚', 'agents.handoffTitle', 'agents.handoffText', 'longarm handoff --to devbox-01 --latest'],
            ] as [string, MessageKey, MessageKey, string][]
          ).map(([icon, title, text, cmd], i) => (
            <Reveal key={title} className="lp-acard" delay={i * 90}>
              <span className="lp-acard-i">{icon}</span>
              <h3>{t(title)}</h3>
              <p>{t(text)}</p>
              <code>{cmd}</code>
            </Reveal>
          ))}
        </div>
      </div>
    </section>
  )
}

// ---- survive + reach -------------------------------------------------------

function Survive() {
  const { t } = useI18n()
  const [ref, inView] = useInView<HTMLDivElement>(0.3)
  const n = useTicker(1400, inView)
  const step = reducedMotion() ? 4 : n % 6
  const events = [t('survive.e1'), t('survive.e2'), t('survive.e3'), t('survive.e4')]
  return (
    <section className="lp-sec lp-survive" ref={ref}>
      <Reveal className="lp-survive-art">
        <img src={sleep} alt={t('survive.alt')} />
      </Reveal>
      <Reveal className="lp-survive-copy" delay={100}>
        <p className="lp-kicker">{t('survive.kicker')}</p>
        <h2>{t('survive.title')}</h2>
        <p className="lp-sub">{t('survive.sub')}</p>
        <ul className="lp-timeline">
          {events.map((e, i) => (
            <li key={e} className={step > i ? 'on' : ''}>
              <span className="lp-tl-dot" />
              {e}
            </li>
          ))}
        </ul>
        <div className="lp-job-steady">
          <span>job 01KQ7Z3M · cargo build --release</span>
          <span className="lp-steady-bar">
            <i />
          </span>
          <b>{t('survive.running')}</b>
        </div>
      </Reveal>
    </section>
  )
}

function Reach() {
  const { t } = useI18n()
  return (
    <section className="lp-sec lp-reach">
      <Reveal className="lp-sec-head center">
        <p className="lp-kicker">{t('reach.kicker')}</p>
        <h2>{t('reach.title')}</h2>
        <p className="lp-sub">{t('reach.sub')}</p>
      </Reveal>
      <Reveal className="lp-race" delay={100}>
        <div className="lp-race-end you">{t('reach.you')}</div>
        <div className="lp-lanes">
          <div className="lp-lane tcp">
            <span className="lp-lane-n">TCP</span>
            <span className="lp-wall" title="NAT">
              NAT
            </span>
            <i className="lp-runner" />
          </div>
          <div className="lp-lane ts">
            <span className="lp-lane-n">Tailscale</span>
            <i className="lp-runner" />
          </div>
          <div className="lp-lane ln">
            <span className="lp-lane-n">{t('reach.longnet')}</span>
            <i className="lp-runner" />
            <span className="lp-win">{t('reach.first')}</span>
          </div>
        </div>
        <div className="lp-race-end them">{t('reach.them')}</div>
      </Reveal>
      <p className="lp-race-note faint">{t('reach.note')}</p>
    </section>
  )
}

// ---- features --------------------------------------------------------------

// id: the message keys f.<id>.title / f.<id>.text
const FEATURES: { icon: string; id: string; cmd?: string; big?: boolean; tint: string }[] = [
  { icon: '⌨', id: 'terminal', cmd: 'longarm attach devbox -s dev', big: true, tint: 'blue' },
  { icon: '⇄', id: 'forward', cmd: 'longarm forward devbox 3000', tint: 'green' },
  { icon: '⟲', id: 'sync', cmd: 'longarm sync .', tint: 'orange' },
  { icon: '🔗', id: 'links', cmd: 'longarm link create api:8080 --on web', tint: 'purple' },
  { icon: '🔑', id: 'ssh', tint: 'sky' },
  { icon: '🖥', id: 'desktop', cmd: 'longarm desktop devbox', tint: 'blue' },
  { icon: '📦', id: 'packages', tint: 'orange' },
  { icon: '⚖', id: 'scheduler', big: true, tint: 'green' },
  { icon: '📊', id: 'tray', tint: 'sky' },
  { icon: '✍', id: 'updates', tint: 'purple' },
]

function Features() {
  const { t } = useI18n()
  return (
    <section className="lp-sec lp-features" id="features">
      <Reveal className="lp-sec-head">
        <p className="lp-kicker">{t('features.kicker')}</p>
        <h2>{t('features.title')}</h2>
      </Reveal>
      <div className="lp-bento">
        {FEATURES.map((f, i) => (
          <Reveal key={f.id} className={`lp-feat t-${f.tint} ${f.big ? 'big' : ''}`} delay={(i % 3) * 80}>
            <span className="lp-feat-i">{f.icon}</span>
            <h3>{t(`f.${f.id}.title` as MessageKey)}</h3>
            <p>{t(`f.${f.id}.text` as MessageKey)}</p>
            {f.cmd && <code>{f.cmd}</code>}
          </Reveal>
        ))}
      </div>
    </section>
  )
}

// ---- get started -------------------------------------------------------------

type OS = 'windows' | 'unix' | 'installed'
type Channel = 'stable' | 'preview' | 'dev'

/** The release channels, most tested first (docs/ci-cd.md "Release channels"): name, help. */
const CHANNELS: [Channel, MessageKey, MessageKey][] = [
  ['stable', 'chan.stable', 'chan.stableHelp'],
  ['preview', 'chan.preview', 'chan.previewHelp'],
  ['dev', 'chan.dev', 'chan.devHelp'],
]

function GetStarted({
  me,
  hubHome,
  providers,
  feedback,
  repo,
}: {
  me: Me | null | undefined
  hubHome: string
  providers?: AuthProvider[]
  feedback: string
  repo: string
}) {
  const { t, list } = useI18n()
  const [rel, setRel] = useState<LatestRelease>()
  const [os, setOS] = useState<OS>(() => (/Windows/i.test(navigator.userAgent) ? 'windows' : 'unix'))
  const [channel, setChannel] = useState<Channel>('stable')
  // the channels this hub has releases of: stable, and preview / dev only
  // when the hub has a release of that channel newer than the more tested
  // ones (a hub serving GitHub's releases has no dev builds)
  const [offered, setOffered] = useState<Channel[]>(['stable'])
  useEffect(() => {
    let alive = true
    const own = (c: Channel) =>
      hubApi.latestRelease(c).then(
        (r) => (r?.version && r.channel === c ? c : null),
        () => null,
      )
    Promise.all([own('preview'), own('dev')]).then((cs) => alive && setOffered(['stable', ...cs.filter((c): c is Channel => c !== null)]))
    return () => {
      alive = false
    }
  }, [])
  useEffect(() => {
    if (!offered.includes(channel)) setChannel('stable')
  }, [offered, channel])
  // Windows: the MSI updates itself only when asked (default: not)
  const [auto, setAuto] = useState(false)
  useEffect(() => {
    setRel(undefined)
    hubApi.latestRelease(channel).then(setRel, () => {})
  }, [channel])
  const base = me?.base_url || location.origin
  const lines = installLines(base, channel, auto)
  const msi = msiFile(rel, 'amd64')
  const msiArm = msiFile(rel, 'arm64')
  const names = (providers ?? []).map((p) => p.label)
  const signIn = names.length ? t('start.accountOf', { providers: list(names) }) : t('start.account')
  const chanName = (c: Channel) => t(CHANNELS.find(([x]) => x === c)![1])
  return (
    <section className="lp-sec lp-start" id="start">
      <Reveal className="lp-sec-head center">
        <p className="lp-kicker">{t('start.kicker')}</p>
        <h2>{t('start.title')}</h2>
        <p className="lp-sub">
          <Rich k="start.sub" vars={{ host: location.host }} />
        </p>
      </Reveal>
      <div className="lp-start-grid">
        {/* step 1 across the page (it has the most to say), steps 2 and 3 side by side below */}
        <Reveal className="lp-install lp-install-main">
          <div className="lp-install-n">1</div>
          <div className="lp-install-top">
            <h3>{t('start.install')}</h3>
            <div className="lp-tabs" role="tablist" aria-label={t('start.yourSystem')}>
              {(
                [
                  ['windows', 'Windows'],
                  ['unix', 'macOS · Linux'],
                  ['installed', t('start.installed')],
                ] as [OS, string][]
              ).map(([k, label]) => (
                <button key={k} role="tab" aria-selected={os === k} className={os === k ? 'on' : ''} onClick={() => setOS(k)}>
                  {label}
                </button>
              ))}
            </div>
            {os !== 'installed' && offered.length > 1 && (
              <div className="lp-tabs lp-chan" role="radiogroup" aria-label={t('start.channel')} data-testid="landing-channel">
                {CHANNELS.filter(([c]) => offered.includes(c)).map(([c, label]) => (
                  <button key={c} role="radio" aria-checked={channel === c} className={channel === c ? 'on' : ''} onClick={() => setChannel(c)}>
                    {t(label)}
                  </button>
                ))}
              </div>
            )}
          </div>
          {os !== 'installed' && (
            <p className="small faint lp-chan-help" data-testid="landing-channel-help">
              {t(CHANNELS.find(([c]) => c === channel)![2])} {rel?.version ? <b>{t('start.version', { version: rel.version })}</b> : null}
              {channel !== 'stable' ? ` ${t('start.chanKeep')}` : null}
            </p>
          )}
          {os === 'windows' && (
            <label className="lp-auto" data-testid="landing-auto">
              <input type="checkbox" checked={auto} onChange={(e) => setAuto(e.target.checked)} />
              <span className="lp-switch" aria-hidden="true" />
              <span>
                <b>{t('start.autoTitle')}</b>{' '}
                <span className="faint">
                  {auto ? t('start.autoOn', { channel: chanName(channel) }) : t('start.autoOff')} {t('start.autoLater')}
                </span>
              </span>
            </label>
          )}
          {os === 'windows' && (
            <div className="lp-install-cols lp-tab-body">
              <div className="lp-install-col">
                <p className="lp-col-title">{t('start.installer')}</p>
                <div className="row wrap">
                  {msi ? (
                    <a className="lp-btn primary" href={msi} data-testid="landing-msi">
                      {t('start.downloadMsi')}
                    </a>
                  ) : (
                    <span className="faint">{t('start.noMsi')}</span>
                  )}
                  {msiArm && (
                    <a className="lp-btn ghost" href={msiArm}>
                      ARM64
                    </a>
                  )}
                </div>
                <p className="small">
                  <Rich k="start.msiHow" />
                </p>
                <p className="small faint">{t('start.msiUpdates')}</p>
              </div>
              <div className="lp-install-col">
                <p className="lp-col-title">{t('start.psTitle')}</p>
                <CopyLine text={lines.windows} testId="landing-ps1" />
                <p className="small faint">{t('start.psAdmin')}</p>
                <CopyLine text={lines.windowsPerUser} testId="landing-ps1-user" />
                <p className="small faint">{t('start.psRemove')}</p>
                <CopyLine text={lines.windowsUninstall} testId="landing-uninstall" />
              </div>
            </div>
          )}
          {os === 'unix' && (
            <div className="lp-install-cols lp-tab-body">
              <div className="lp-install-col">
                <p className="lp-col-title">{t('start.shTitle')}</p>
                <CopyLine text={lines.unix} testId="landing-sh" />
                <p className="small faint">{t('start.shHow')}</p>
              </div>
              <div className="lp-install-col">
                <p className="lp-col-title">{t('start.packages')}</p>
                <p className="small">
                  <Rich k="start.packagesText" vars={{ readme: repo ? <a href={`${repo}#quick-start`}>{t('start.readme')}</a> : t('start.readme') }} />
                </p>
              </div>
            </div>
          )}
          {os === 'installed' && (
            <div className="lp-tab-body">
              <p className="small">{t('start.loginText')}</p>
              <CopyLine text={`longarmd login ${location.host} --role both`} />
            </div>
          )}
        </Reveal>
        <Reveal className="lp-install" delay={120}>
          <div className="lp-install-n">2</div>
          <h3>{t('start.s2.title')}</h3>
          <p className="small">{t('start.s2.text', { account: signIn })}</p>
          {/* an example of what the tray shows - not a code to type */}
          <div className="lp-mini-code" data-testid="landing-code-example">
            <span className="lp-example">{t('start.example')}</span>
            <span>{location.host}/link</span>
            <b>BCDF-GHJK</b>
          </div>
        </Reveal>
        <Reveal className="lp-install" delay={240}>
          <div className="lp-install-n">3</div>
          <h3>{t('start.s3.title')}</h3>
          <CopyLine text="longarm ls" />
          <CopyLine text="longarm run -- pnpm test" />
          <CopyLine text="longarm skill install" />
          <p className="small faint">{t('start.s3.note')}</p>
        </Reveal>
      </div>
      <Reveal className="lp-final">
        <img src={wave} alt="" className="lp-final-mascot" />
        <div>
          <h2>{t('final.title')}</h2>
          <p className="lp-sub">{me ? t('final.signedIn', { user: me.user }) : t('final.signedOut')}</p>
          <div className="lp-cta">
            {me ? (
              <Link to={hubHome} className="lp-btn primary lg">
                {t('auth.openHub')}
              </Link>
            ) : (
              <Link to="/login" className="lp-btn primary lg">
                {t('final.signInTo', { host: location.host })}
              </Link>
            )}
            {repo && (
              <a className="lp-btn ghost lg" href={docs(repo)}>
                {t('final.docs')}
              </a>
            )}
          </div>
          {feedback && (
            <p className="lp-feedback">
              {t('final.feedback')}{' '}
              <a href={feedback} target="_blank" rel="noreferrer" data-testid="landing-feedback">
                {t('final.tellUs')}
              </a>
            </p>
          )}
        </div>
      </Reveal>
    </section>
  )
}

function Footer({ version, feedback, repo }: { version?: string; feedback: string; repo: string }) {
  const { t } = useI18n()
  return (
    <footer className="lp-foot">
      <span className="lp-logo">
        <img src={mascot} alt="" width={26} height={26} />
        <span>Longarm</span>
      </span>
      <span className="faint">
        {t('foot.tagline')}
        {version ? ` · ${t('foot.hub', { version })}` : ''}
      </span>
      <span className="spacer" />
      {feedback && (
        <a href={feedback} target="_blank" rel="noreferrer">
          {t('foot.feedback')}
        </a>
      )}
      {repo && (
        <>
          <a href={repo} data-testid="landing-repo">
            GitHub
          </a>
          <a href={docs(repo)}>{t('foot.usage')}</a>
          <a href={docsURL(repo, 'design.md')}>{t('foot.design')}</a>
          <a href={docsURL(repo, 'security.md')}>{t('foot.security')}</a>
          <a href={`${repo}#run-your-own-hub`}>{t('foot.ownHub')}</a>
        </>
      )}
      <a href="/status">{t('foot.status')}</a>
      <a href="/licenses.txt">{t('foot.licenses')}</a>
      <a href="/privacy">{t('foot.privacy')}</a>
      <LanguagePicker className="lp-lang" />
    </footer>
  )
}

/** The front page; `me`: undefined while loading, null when signed out. */
export default function LandingPage({ me, hubHome }: { me: Me | null | undefined; hubHome: string }) {
  // the hub's sign-in providers (the install steps) and feedback link, public
  const [auth, setAuth] = useState<{ providers?: AuthProvider[]; feedback_url?: string; repo_url?: string }>()
  useEffect(() => {
    hubApi.authInfo().then(
      (i) => setAuth({ ...i, providers: i.providers ?? (i.entra ? [{ id: '', label: 'Microsoft' }] : []) }),
      () => setAuth({}),
    )
  }, [])
  const repo = repoURL(auth?.repo_url ?? me?.repo_url)
  const feedback = feedbackURL(auth?.feedback_url ?? me?.feedback_url, repo)
  const { t } = useI18n()
  const title = t('doc.title')
  useEffect(() => {
    document.title = title
  }, [title])
  useEffect(() => {
    document.documentElement.classList.add('lp-root')
    return () => document.documentElement.classList.remove('lp-root')
  }, [])
  return (
    <div className="lp" data-testid="landing">
      <div className="lp-bg" aria-hidden="true">
        <i className="b1" />
        <i className="b2" />
        <i className="b3" />
      </div>
      <TopBar me={me} hubHome={hubHome} />
      <main>
        <Hero me={me} hubHome={hubHome} film={!!filmURL(repo)} />
        <Film src={filmURL(repo)} />
        <BeforeAfter />
        <HowItWorks />
        <Agents />
        <Survive />
        <Reach />
        <Features />
        <GetStarted me={me} hubHome={hubHome} providers={auth?.providers} feedback={feedback} repo={repo} />
      </main>
      <Footer version={me?.version} feedback={feedback} repo={repo} />
    </div>
  )
}
