// JSON shapes of the hub API and the local control APIs (protojson with
// proto field names: 64-bit integers arrive as strings, timestamps as
// RFC 3339 strings, enums as their names, bytes as base64).

export type Int64 = string | number

export interface AgentStat {
  sessions?: number
  processes?: number
  mem_bytes?: Int64
}

export interface ProcGroup {
  name: string
  count?: number
  mem_bytes?: Int64
  cpu_percent?: number
}

export interface MetricsSnapshot {
  time?: string
  cpu_percent?: number
  threads?: number
  mem_total_bytes?: Int64
  mem_used_bytes?: Int64
  /** a Hyper-V Dynamic Memory guest: the ceiling it can grow to (0 = static) */
  mem_max_bytes?: Int64
  jobs_running?: number
  uptime_seconds?: Int64
  nproc?: number
  agents?: Record<string, AgentStat>
  top_cpu?: ProcGroup[]
  top_mem?: ProcGroup[]
  disk_free_bytes?: Int64
  disk_total_bytes?: Int64
  /** bytes per second over the last interval, loopback excluded */
  net_rx_bytes_per_sec?: Int64
  net_tx_bytes_per_sec?: Int64
}

export interface ToolchainReport {
  profile?: string
  revision?: Int64
  state?: string
  error?: string
  versions?: Record<string, string>
  updated_at?: string
}

export interface NodeInfo {
  name: string
  role?: string
  state?: string
  online?: boolean
  draining?: boolean
  drain_reason?: string
  labels?: Record<string, string>
  os?: string
  arch?: string
  version?: string
  hostname?: string
  endpoints?: string[]
  metrics?: MetricsSnapshot
  last_seen?: string
  joined_at?: string
  cert_not_after?: string
  mirrors?: string[]
  profile?: string
  toolchain?: ToolchainReport
  jobs_active?: number
  reserved_gb?: number
  admin_drain?: boolean
  warm_repos?: string[]
  max_jobs?: number
  reserved_mem_gb?: number
  isolation?: string // workers: "shared" | "per-user"
  user?: string // clients/admins: the user the node's certificates belong to
  owner?: string // workers: the user who registered it ("" = no owner)
  /** an admin worker: runs commands as SYSTEM on its machine; owner-only, never shared, never placed */
  admin_worker?: boolean
  /** the node's immutable ID (docs/security.md "Node identity"); name is its display name */
  id?: string
  /** the name in the node's current certificate (differs from name after a rename until it renews) */
  cert_name?: string
  /** a worker and its admin worker on the same machine: the other one's ID */
  companion_id?: string
  /** workers: the machine it runs on (a session worker and its admin worker share the session worker's name) */
  machine?: string
  /** workers: the other worker on the same machine (session <-> admin worker), if any: the name of companion_id */
  companion?: string
  /** workers with an owner: who else may use it */
  shares?: WorkerShares
  /** workers: a newer release they can't install themselves (MSI installs, user-session workers) */
  update_available?: UpdateAvailable
  /** workers: an update of the machine in progress, or how the last one ended (lib/update.ts) */
  update?: NodeUpdate
  /** workers: how Remote Desktop / Windows App reaches the machine: devbox, cloudpc, rdp ("" / unset: it doesn't) */
  remote_desktop?: string
}

/** The hub's view of an update of a worker's machine (internal/hub/updatestate.go). */
export interface NodeUpdate {
  /** requested | updating | timed_out | failed | mismatch | restart_pending */
  state?: string
  from?: string
  to?: string
  /** owner | rollout | auto | local */
  initiator?: string
  /** checking | downloading | verifying | installing | restarting | health_check */
  phase?: string
  bytes_done?: Int64
  bytes_total?: Int64
  started_at?: string
  deadline?: string
  updated_at?: string
  /** msi | self */
  method?: string
  /** the worker's words (its owner and admins only) */
  error?: string
  code?: string
  /** false: the hub only knows it asked (an older worker) */
  reported?: boolean
  offline_since?: string
  /** the companion whose update this is (one MSI updates both workers of a machine) */
  via?: string
  jobs_keep_running?: boolean
  finished_at?: string
  attempt?: string
  message?: string
}

export interface WorkerShares {
  users?: string[]
  teams?: string[]
  everyone?: boolean
}

export interface UpdateAvailable {
  version?: string
  /** why the node can't update itself */
  reason?: string
  /**
   * how its owner's `longarm worker update` installs it: "msi" (the machine's
   * Longarm Update service), "none" (it can't: reason says why); empty from
   * workers before 0.1.19
   */
  method?: string
}

/** GET /releases/latest.json: the hub's newest complete stable release ("" = none). */
export interface LatestRelease {
  version: string
  /** the channel of the release returned (a more tested one when the asked channel has nothing newer) */
  channel?: string
  files?: { name: string; sha256: string; size: number; os?: string; arch?: string; kind?: string; signed?: boolean }[]
}

export type JobState =
  | 'JOB_STATE_UNSPECIFIED'
  | 'JOB_STATE_QUEUED'
  | 'JOB_STATE_ASSIGNED'
  | 'JOB_STATE_PREPARING'
  | 'JOB_STATE_RUNNING'
  | 'JOB_STATE_DONE'
  | 'JOB_STATE_FAILED'
  | 'JOB_STATE_KILLED'
  | 'JOB_STATE_LOST'

export interface JobSpec {
  id: string
  name?: string
  argv?: string[]
  cwd?: string
  labels?: Record<string, string>
  submitted_by?: string
  owner?: string // the user the job belongs to (older jobs: from submitted_by)
  share_teams?: string[] // read-only sharing: "team" (every team of the owner) or "team:<name>"
}

export interface Job {
  spec: JobSpec
  state?: JobState
  has_exit_code?: boolean
  exit_code?: number
  created_at?: string
  started_at?: string
  ended_at?: string
  log_size?: Int64
  reason?: string
}

export interface FleetJob {
  worker: string
  job: Job
  updated_at?: string
  worker_online?: boolean
  worker_id?: string
}

export interface FleetEvent {
  time?: string
  kind: string
  node?: string
  node_id?: string
  job?: FleetJob
  node_info?: NodeInfo
  message?: string
}

export interface LogChunk {
  offset?: Int64
  data?: string // base64
}

export interface JoinCode {
  code?: string
  id?: string
  role?: string
  expires_at?: string
  labels?: Record<string, string>
  profile?: string
  created_by?: string
  used?: boolean
  used_by?: string
  name?: string
}

export interface ToolSpec {
  name: string
  version: string
}

export interface Profile {
  name: string
  tools?: ToolSpec[]
  revision?: Int64
  updated_at?: string
  rollout?: string
  canary?: string
  message?: string
}

export interface AuditRecord {
  node?: string
  time?: string
  who?: string
  method?: string
  json?: string
}

export interface MetricsPoint {
  time?: string
  cpu?: number
  mem?: number
  /** percent of the data dir's volume used */
  disk?: number
  /** bytes per second */
  net_rx?: number
  net_tx?: number
}

export interface LinkSample {
  time?: string
  rtt_ms?: number
}

export interface LegStatus {
  transport?: string
  endpoint?: string
  kind?: string
  detail?: string
  nat?: string
  rtt_ms?: number
  up?: boolean
  error?: string
  since?: string
  active?: boolean
  history?: LinkSample[]
  relay_since?: string
  label?: string
}

export interface WorkerLink {
  worker?: string
  legs?: LegStatus[]
  state?: string
  since?: string
  active?: string
  rtt_ms?: number
}

export interface LinkReport {
  client?: string
  time?: string
  links?: WorkerLink[]
}

export interface HubLink {
  address?: string
  connected?: boolean
  error?: string
  since?: string
  node_state?: string
  /** the hub refuses this node's certificate (revoked, removed): sign in again */
  refused?: boolean
  cert_not_after?: string
}

export interface PoolWorker {
  name: string
  state?: string
  since?: string
  source?: string
  metrics?: MetricsSnapshot
  history?: MetricsPoint[]
  link?: WorkerLink
  node?: NodeInfo
  error?: string
  my_jobs?: number
}

export interface PoolView {
  time?: string
  source?: string
  hub?: HubLink
  workers?: PoolWorker[]
  transport?: string // transport policy (longarm transport)
  identity?: string
  firewall?: FirewallStatus // the daemon's longarm.exe (Windows only)
  user?: string // the Longarm user this client acts as (newer daemons)
}

/** Windows Firewall verdict for longarm.exe / longarmd.exe (unset outside Windows). */
export interface FirewallStatus {
  program?: string
  ok?: boolean
  allowed?: boolean
  blocking?: string[]
  problem?: string
  fix?: string // run elevated
}

export interface ForwardInfo {
  worker?: string
  target?: string
  local_addr?: string
  url?: string
  connections?: Int64
  started_at?: string
  error?: string
}

export interface LocalLimits {
  max_jobs?: number
  reserved_mem_gb?: number
}

export interface WorkerStatus {
  name?: string
  version?: string
  data_dir?: string
  endpoints?: string[]
  hub?: HubLink
  state?: { draining?: boolean; reason?: string; max_jobs?: number; reserved_mem_gb?: number }
  jobs_running?: number
  sessions_running?: number
  toolchain?: ToolchainReport
  cert_not_after?: string
  metrics?: MetricsSnapshot
  revoked_certs?: number
  pid?: number
  limits?: LocalLimits
  os?: string
  arch?: string
  firewall?: FirewallStatus
}

export interface ClientStatus {
  identity?: string
  hub?: HubLink
  forwards?: number
  started_at?: string
  pid?: number
  version?: string
  config_dir?: string
  transport?: string
  firewall?: FirewallStatus
}

export interface Me {
  user: string
  hub: string
  version: string
  hub_address?: string
  ca_fingerprint?: string
  base_url?: string
  role?: 'admin' | 'user' // missing: an older hub (administrator)
  tenant?: string // the Longarm user the login acts as
  teams?: string[]
  tenancy?: boolean // users are separated
  quota?: Quota // effective quota (normalized from protojson camelCase)
  usage?: QuotaUsage
  feedback_url?: string // the hub's [web] feedback_url (missing: an older hub)
  repo_url?: string // the hub's [web] repo_url (missing: an older hub)
}

// ---------------------------------------------------------------- tenancy

/** A user's quota; zero / missing fields: no limit (or the hub's default). */
export interface Quota {
  max_jobs?: number
  max_mem_gb?: number
  max_jobs_per_worker?: number
  max_mem_gb_per_worker?: number
  max_sessions_per_worker?: number
  job_mem_gb?: number
  max_job_mem_gb?: number
  job_cpus?: number
  max_job_cpus?: number
}

export interface QuotaUsage {
  jobs?: number
  mem_gb?: number
}

/** A Longarm user (a person sharing the hub), not a panel login. */
export interface TenantUser {
  name: string
  teams?: string[]
  quota?: Quota // overrides of the default quota
  disabled?: boolean
  created_at?: string
  created_by?: string
  devices?: string[] // no longer filled by the hub: see device_count
  device_count?: number // client / admin devices of the user
  worker_count?: number // workers the user owns
  usage?: QuotaUsage
  panel?: boolean // has a web panel login
}

/** Admin.FleetSummary (/api/admin/summary): the admins' only fleet-wide view - counts, no names. */
export interface FleetCounts {
  workers?: number
  workers_online?: number
  admin_workers?: number
  admin_workers_online?: number
  clients?: number
  pending?: number
}

export interface VersionCount {
  version?: string
  workers?: number
  online?: number
  clients?: number // devices (per-user versions)
}

export interface UserFleetSummary {
  user?: string // "" / absent = workers with no owner
  counts?: FleetCounts
  versions?: VersionCount[] // with rows: the user's machines by version - aggregates only
}

/** A row of GET /api/traffic/history (internal/hub/traffichistory.go). */
export interface TrafficHistoryRow {
  t: string // the bucket's start
  kind?: string // grpc, relay, http; p2p: between machines
  user?: string
  node?: string // "(other users)": machines an administrator doesn't see
  node_id?: string
  detail?: string // grpc: the method; http: api, panel, signin, downloads, meta
  bytes_in: number
  bytes_out: number
}

/** GET /api/traffic/history: bytes per bucket and the chosen columns. */
export interface TrafficHistory {
  since: string
  until: string
  step: 'hour' | 'day' | 'all'
  by: string[]
  user?: string // whose rows ("" = everybody's: an administrator)
  rows: TrafficHistoryRow[]
  bytes_in: number // the hub's own (grpc, relay, http)
  bytes_out: number
  p2p_bytes_in?: number // between machines: not the hub's (kind p2p)
  p2p_bytes_out?: number
  egress_usd_per_gb?: number
  egress_usd?: number
}

export interface FleetSummary {
  time?: string
  users?: UserFleetSummary[]
  totals?: FleetCounts
  worker_versions?: VersionCount[]
  tenancy?: boolean
}

export interface ListUsersResponse {
  users: TenantUser[]
  default_quota?: Quota
  tenancy?: boolean
}

export interface PutUserRequest {
  name: string
  create?: boolean
  set_teams?: boolean
  teams?: string[]
  set_quota?: boolean
  quota?: Quota
  set_disabled?: boolean
  disabled?: boolean
  join_code?: boolean // also issue a client join code for a device
  ttl?: string // protojson Duration, e.g. "86400s"
  device?: string
  admin?: boolean // the join code issues an admin certificate
  panel?: boolean // create / reset a panel login (password + TOTP, shown once)
}

export interface PutUserResponse {
  user?: TenantUser
  join_code?: JoinCode
  panel_password?: string
  totp_secret?: string
  otpauth?: string
}

export interface RemoveUserResponse {
  revoked?: string[] // no longer filled: see revoked_count
  revoked_count?: number
  purge?: boolean
}

export interface Team {
  name: string
  members?: string[]
}

/** A web panel account (GET /api/users). */
export interface PanelLogin {
  name: string
  created_at?: string
  role?: string // "admin" | "user"
  tenant?: string // role user: the Longarm user it acts as
}

// ---------------------------------------------------------------- port links

/** As the listening worker last reported it (normalized from either JSON spelling). */
export interface PortLinkStatus {
  id?: string
  state?: string // "pending" (not reported yet) | "listening" | "error"
  error?: string // last listen / dial error
  connections?: Int64 // accepted so far
  active?: number // open now
  bytes_sent?: Int64 // from -> to
  bytes_received?: Int64 // to -> from
  path?: string // last transport path to `to` ("tcp/direct 1ms")
  updated_at?: string
  refused?: Int64 // local connections refused (not the owner's)
}

/** 127.0.0.1:<listen_port> on worker `from` -> 127.0.0.1:<port> on worker `to` (longarm link). */
export interface PortLink {
  id: string
  owner?: string
  from?: string
  to?: string
  port?: number
  listen_port?: number
  created_at?: string
  expires_at?: string
  job_id?: string // the link goes when this job on `from` ends
  created_by?: string // certificate identity ("client/alice-laptop")
  status?: PortLinkStatus
  from_id?: string
  to_id?: string
}
