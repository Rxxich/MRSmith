export type Behavior = 'auto' | 'domain' | 'ipcidr' | 'classical'
export type OutputFormat = 'mrs' | 'yaml' | 'txt' | 'list'
export type InputFormat = 'auto' | 'mrs' | 'yaml' | 'text'
export type Status = 'pending' | 'ok' | 'error'
export type ExcludeMode = 'exact' | 'tree' | 'parents' | 'cut'

export interface Exclusion {
  rule: string
  mode: ExcludeMode
}

export interface Me {
  user: { username: string; passwordChangedAt: string; mustChangePassword: boolean; totp: boolean; recoveryLeft: number }
  csrf: string
  publicUrl: string
  panelPath: string
  version: string
  limits: { maxUpload: number; maxFetch: number }
  formats: OutputFormat[]
}

/** How often a published file was fetched. A check is a "not modified" answer. */
export interface Counter {
  downloads: number
  checks: number
  lastAt?: string
}

export interface SourceState {
  status: Status
  error?: string
  checkedAt?: string
  changedAt?: string
  sha256?: string
  size: number
  rules: number
  invalid: number
  invalidSample?: string[]
  detectedFormat?: InputFormat
  detectedBehavior?: Behavior
  cacheKey?: string
}

export interface Source {
  id: string
  type: 'url' | 'object'
  url?: string
  bucket?: string
  key?: string
  format: InputFormat
  bareAsSuffix: boolean
  state: SourceState
}

export interface OutputInfo {
  size: number
  sha256?: string
  verified: boolean
  error?: string
  /** Set when the file keeps only part of a mixed set (MRS of a classical set). */
  behavior?: Behavior
  count?: number
  dropped?: Record<string, number>
  translated?: number
}

export interface RulesetState {
  status: Status
  error?: string
  lastRunAt?: string
  lastChangeAt?: string
  nextRunAt?: string
  behavior?: Behavior
  count: number
  domains: number
  cidrs: number
  classical: number
  skipped: number
  dropped?: Record<string, number>
  optimized: number
  still?: { rule: string; by: string }[]
  outputs?: Partial<Record<OutputFormat, OutputInfo>>
  hash?: string
  durationMs: number
}

/** GET /api/rulesets (the list) sends include and exclude as null and omits state.still. */
export interface Ruleset {
  id: string
  name: string
  slug: string
  description: string
  behavior: Behavior
  formats: OutputFormat[]
  sources: Source[]
  include: string[]
  exclude: Exclusion[]
  optimize: boolean
  aggregateIP: boolean
  noResolve: boolean
  intervalMin: number
  private: boolean
  notify: boolean
  token?: string
  createdAt: string
  updatedAt: string
  state: RulesetState
  downloads?: Partial<Record<OutputFormat, Counter>>
  running: boolean
  /** Waits in the update queue behind other sets. */
  queued?: boolean
  retry?: RetryState
}

/** Failed automatic updates: retries after 1, 5 and 10 minutes, then the
 *  planned interval and a notice. */
export interface RetryState {
  failures?: number
  nextAt?: string
  gaveUp?: boolean
  error?: string
}

export interface SourceInput {
  id?: string
  type: 'url' | 'object'
  url?: string
  bucket?: string
  key?: string
  format: InputFormat
  bareAsSuffix: boolean
}

export interface RulesetInput {
  name: string
  slug: string
  description: string
  behavior: Behavior
  formats: OutputFormat[]
  sources: SourceInput[]
  include: string[]
  exclude: Exclusion[]
  optimize: boolean
  aggregateIP: boolean
  noResolve: boolean
  intervalMin: number
  private: boolean
  notify: boolean
}

export interface RulesetEvent {
  id: string
  time: string
  rulesetId: string
  rulesetName: string
  kind: 'changed' | 'unchanged' | 'error'
  trigger: string
  added: number
  removed: number
  total: number
  sampleAdded?: string[]
  sampleRemoved?: string[]
  message?: string
  /** The full lists of added and removed rules are kept. */
  hasDiff?: boolean
  /** Set on entries about a mirror: its folder. added counts downloaded
   *  files, total the files on the server. */
  mirror?: string
  version?: string
}

/** One page of a build's full change list. */
export interface DiffPage {
  kind: 'added' | 'removed'
  added: number
  removed: number
  total: number
  items: string[]
}

export interface Bucket {
  name: string
  public: boolean
  system: boolean
  managed: boolean
  createdAt: string
  objects: number
  bytes: number
}

export interface StorageObject {
  bucket: string
  key: string
  size: number
  contentType: string
  sha256: string
  createdAt: string
  updatedAt: string
  origin?: string
  downloads?: Counter
}

export interface Listing {
  prefix: string
  folders: string[]
  objects: StorageObject[]
  total: number
  totalBytes: number
}

export interface ConvertSummary {
  input: {
    format: InputFormat
    behavior: Behavior
    lines: number
    invalidCount: number
    invalid: string[]
    size: number
    name: string
  }
  result: {
    behavior: Behavior
    count: number
    domains: number
    cidrs: number
    classical: number
    skipped: number
    dropped?: Record<string, number>
    optimized: number
    sample: string[]
    supported: Record<OutputFormat, boolean>
    /** The part of a mixed list that goes into an MRS file. */
    mrs?: { behavior: Behavior; count: number; dropped?: Record<string, number>; translated: number; sample: string[] }
    mrsError?: string
    target?: OutputFormat
    saved?: { bucket: string; key: string }
  }
}

export interface Overview {
  rulesets: { total: number; ok: number; errors: number; rules: number; sources: number; auto: number }
  storage: { buckets: number; objects: number; bytes: number }
  events: RulesetEvent[]
  version: string
}

export interface SessionInfo {
  id: string
  current: boolean
  createdAt: string
  lastSeen: string
  expiresAt: string
  ip: string
  userAgent: string
}

export type DownloadOutcome = 'ok' | 'not-modified' | 'aborted' | 'bad-token' | 'missing' | 'private' | 'error'

export interface DownloadHit {
  time: string
  ip: string
  userAgent: string
  kind: 'ruleset' | 'file'
  rulesetId?: string
  bucket?: string
  key?: string
  name: string
  outcome: DownloadOutcome
  bytes?: number
  size?: number
  /** Whose request it was by the logs of the nodes: one client, or one of these. */
  users?: string[]
  /** The node it came through, and the client's own address then. */
  node?: string
  from?: string
}

/** An address or a program of a client, and when it was there last. */
export interface DownloadSeen {
  name: string
  node?: string
  hits: number
  lastAt: string
}

export interface DownloadFile {
  name: string
  rulesetId?: string
  bucket?: string
  key?: string
  downloads: number
  checks: number
  failed: number
  lastAt: string
  outcome: DownloadOutcome
}

/** Everything one client fetched. The key: u:ID when it is known, n:node or i:IP when not. */
export interface DownloadClient {
  key: string
  users?: string[]
  node?: string
  downloads: number
  checks: number
  failed: number
  firstAt: string
  lastAt: string
  files: DownloadFile[]
  moreFiles?: number
  addrs: DownloadSeen[]
  moreAddrs?: number
  agents: DownloadSeen[]
}

/** One page of the journal of public downloads. */
export interface DownloadJournal {
  totals: { hits: number; downloads: number; checks: number; failed: number; clients: number; known: number; since?: string; keep: number }
  total: number
  recent: DownloadHit[]
  clients: DownloadClient[]
}

export interface ProxyInfo {
  url: string
  remoteDns: boolean
  auth: boolean
}

export interface Integrations {
  githubProxy: ProxyInfo | null
  telegram: { enabled: boolean; chats: number; proxy: ProxyInfo | null }
  /** Events by name: write about them or not. */
  notices: Record<string, boolean>
  /** Downloads what does not come directly, while spareOn. */
  spareProxy: ProxyInfo | null
  spareOn: boolean
}

export interface AuditCandidate {
  id: string
  kind: 'ruleset' | 'object'
  name: string
  detail: string
  rules: number
  size: number
  system: boolean
}

export interface AuditProvider extends AuditCandidate {
  behavior?: Behavior
  error?: string
}

export interface AuditOcc {
  p: number
  rule: string
  remove?: boolean
  keep?: boolean
  inner?: boolean
}

export type AuditKind = 'same' | 'covered' | 'inner'

export interface AuditFinding {
  id: number
  kind: AuditKind
  value: string
  occ: AuditOcc[]
}

export interface AuditPair {
  from: number
  to: number
  same: number
  covered: number
  inner: number
  wide: number
}

export interface AuditReport {
  id: string
  createdAt: string
  durationMs: number
  providers: AuditProvider[]
  totals: { providers: number; rules: number; findings: number; same: number; covered: number; inner: number; removable: number }
  pairs: AuditPair[]
  truncated: boolean
}

export interface AuditFixResult {
  provider: string
  action: 'excluded' | 'rewritten' | 'optimized'
  removed: number
  error?: string
}

export interface LookupMatch {
  rule: string
  relation: 'match' | 'inside' | 'text'
}

export interface LookupHit {
  id: string
  kind: 'ruleset' | 'object'
  name: string
  detail: string
  system: boolean
  matches: LookupMatch[]
  more: number
}

export interface LookupResult {
  query: string
  mode: 'domain' | 'ip' | 'text'
  checked: number
  hits: LookupHit[]
}

export type BackupKind = 'auto' | 'manual' | 'before-restore'

/** What an archive holds, read from its manifest.json. */
export interface BackupManifest {
  app: string
  format: number
  version: string
  createdAt: string
  kind: BackupKind
  server?: string
  linkBase?: string
  rulesets: number
  names?: string[]
  buckets: number
  objects: number
  bytes: number
  skipped?: number
  /** Nodes, certificates and settings, under a password. */
  locked?: { nodes: number; certs: number; dns: number }
}

export interface BackupFile {
  name: string
  size: number
  modTime: string
  /** Made by the schedule here: removed when there are too many. */
  auto: boolean
  /** Made by another panel, e.g. brought over from the old server. */
  foreign: boolean
  manifest?: BackupManifest
  /** The panel has the password of the locked part. */
  opens?: boolean
  error?: string
}

export interface BackupRestoreResult {
  createdAt: string
  rulesets: number
  objects: number
  bytes: number
  oldBase?: string
  newBase?: string
  rebased: number
  safety?: string
  /** Nodes, certificates and settings were restored too. */
  servers?: boolean
  nodes?: number
  certs?: number
}

export interface BackupJob {
  op: 'create' | 'restore' | 'send'
  kind?: BackupKind
  name?: string
  startedAt: string
  finishedAt?: string
  error?: string
  restore?: BackupRestoreResult
}

export interface BackupSettings {
  everyHours: number
  keep: number
  telegram: boolean
}

export interface BackupStatus {
  dir: string
  ready: boolean
  problem?: string
  settings: BackupSettings
  telegram: boolean
  lastAutoAt?: string
  nextAutoAt?: string
  lastError?: string
  /** The last archive Telegram has not taken; without nextAt there are no more tries. */
  unsent?: { file: string; error: string; tries: number; nextAt?: string }
  job: BackupJob | null
  last: BackupJob | null
  files: BackupFile[]
  /** Since when nodes and certificates go into archives. */
  locked?: string
}

export type MirrorKind = 'manifest' | 'file' | 'release'

export interface MirrorFile {
  name: string
  size: number
  sha256?: string
  source: string
  picked: boolean
  mirrored: boolean
  key?: string
  /** The name in latest/ links: for a release file, without the version. */
  stable?: string
}

export interface MirrorProgress {
  file: string
  index: number
  count: number
  done: number
  total: number
}

export interface Mirror {
  id: string
  name: string
  kind: MirrorKind
  url: string
  all?: boolean
  assets?: string[]
  intervalHours: number
  /** Fields set over the manifest's own on every sync; null removes one. */
  fields?: Record<string, unknown>
  /** A release mirror takes pre-releases too. */
  prerelease?: boolean
  baseUrl: string
  createdAt: string
  updatedAt: string
  state: {
    status: 'pending' | 'syncing' | 'ok' | 'error'
    version?: string
    prerelease?: boolean
    checkedAt?: string
    syncedAt?: string
    nextCheckAt?: string
    error?: string
    files?: MirrorFile[]
    bytes: number
    progress?: MirrorProgress
  }
  syncing: boolean
  /** The mirror's own address: the manifest copy or the file. */
  link?: string
  fixedBase: boolean
}

export interface MirrorInput {
  id: string
  name: string
  kind: MirrorKind
  url: string
  all: boolean
  assets: string[]
  intervalHours: number
  fields?: Record<string, unknown>
  prerelease: boolean
  baseUrl: string
}

/** What a link turned out to be. */
export interface MirrorPreview {
  kind: MirrorKind
  name: string
  id: string
  version?: string
  files: MirrorFile[]
  /** The manifest's top-level fields besides assets. */
  fields?: string[]
  /** The release shown is a pre-release; the repository has some. */
  prerelease?: boolean
  hasPrerelease?: boolean
}

// ---- IP information -----------------------------------------------------------

/** What is known about one address or network. */
export interface IPInfo {
  query: string
  network?: string
  asn?: number
  org?: string
  country?: string
  countryName?: string
  region?: string
  city?: string
  /** The two city databases do not confirm each other. */
  doubt?: boolean
  /** Autonomous systems inside a network that is not one owner's. */
  owners?: number
  many?: boolean
  notIp?: boolean
}

export interface IPBase {
  kind: 'asn' | 'country' | 'city' | 'geolite4' | 'geolite6' | 'geoasn' | 'bgpasn'
  /** 2026-12, or 2026-12-20 for those that come out more often. */
  month: string
  built: string
  size: number
}

export interface IPInfoStatus {
  enabled: boolean
  cities: boolean
  precise: boolean
  bases: IPBase[]
  updating: boolean
  error?: string
  checkedAt?: string
  credits: { text: string; url: string }[]
}

export interface OwnerShare {
  asn?: number
  org?: string
  country?: string
  name?: string
  count: number
}

export interface OwnersSummary {
  networks: number
  owners: OwnerShare[]
  otherOwners: number
  countries: OwnerShare[]
  otherCountries: number
  unknown: number
}

export interface ASEntry {
  asn: number
  org: string
  networks: number
}

// ---- MetaCubeX catalog --------------------------------------------------------

export type CatalogKind = 'site' | 'ip' | 'asn'

export interface CatalogList {
  sites: string[]
  ips: string[]
  fetchedAt: string
  /** The prefix and suffix around a name that make its link. */
  links?: Record<CatalogKind, [string, string]>
}

export interface CatalogPreview {
  url: string
  count: number
  sample: string[]
}

// ---- torrents ---------------------------------------------------------------

export interface TorrentReport {
  from: string
  to: string
  secs: number
  all: number
  udp: number
  tcp: number
  /** Bytes nobody was found for. */
  unknown: number
  /** Bytes that look like updates of games. */
  game: number
  /** Bytes of encrypted torrents, told by how the client behaves. */
  guess: number
  /** The rest of the traffic: not proved but likely, sites, other TCP, all else, and what agents before 1.2.3 did not tell apart. */
  maybe: number
  web: number
  rest: number
  other: number
  blind: number
  /** How many peers clients were cut off from. */
  cut: number
  /** Places where a client without a torrent was cut off too. */
  otherCut: number
  /** Blocking was on for some of the time. */
  blocked: boolean
  clients: { user: string; ips: string[] | null; nodes: string[] | null; udp: number; tcp: number; conns: number; guess: number; maybe: number; maybeTcp: number; cut: number; first: string; last: string; times: number; peers: number; game: number; gamePort?: number }[]
  /** Peers that clients without a torrent went to as well. */
  others: { host: string; port: number; conns: number; cut: boolean; users: string[] | null; last: string; asn?: number; org?: string; country?: string; countryName?: string; city?: string }[]
  clientsTotal: number
  othersTotal: number
  otherConns: number
  otherUsers: number
  step: number
  timeline: { at: string; udp: number; tcp: number }[]
  xrayBlocked: number
  keepDays: number
  /** Ports of peers that blocking leaves alone. */
  ports: number[]
}

// ---- nodes ------------------------------------------------------------------

export type NodeMode = 'observe' | 'manage'

export interface NodeInfo {
  hostname: string
  os: string
  kernel: string
  arch: string
  cpus: number
  cpuModel?: string
  /** Physical cores; cpus counts threads. */
  cpuCores?: number
  memTotal: number
  diskTotal: number
  bootTime?: string
  agent: string
  mode: NodeMode
  targets?: NodeTarget[]
  /** logBytes and rotate (the logrotate file) come from agents since 1.2.1. */
  xray?: { accessLog?: string; errorLog?: string; note?: string; logBytes?: number; rotate?: string; logDays?: number }
  crowdsec?: CrowdSecStatus
  /** The nftables guard of remnanode-tools, when the agent found it. */
  guard?: GuardStatus
  /** The torrent watch; agents before 1.2.2 say nothing of it, before 1.2.3 they cannot block. */
  torrent?: { mode?: string; block?: boolean; noTcp?: boolean; error?: string }
  /** Public addresses on the node's interfaces. */
  addrs?: string[]
  /** Where the agent found the panel on its own server. */
  local?: string
  remnanode?: RemnanodeStatus
  /** How the server is tuned: optimization, sshd, updates. */
  system?: SystemStatus
  packages?: PackagesStatus
  /** The agent looks after the server's connection: agents since 1.2.6 that have somebody to ask. */
  breaks?: boolean
  /** Which images besides the official one the agent can install a node from: agents since 1.2.7. */
  nodeImages?: string[]
  /** The running containers and the new images for them; none: no Docker, or an agent before 1.2.7. */
  docker?: ImagesStatus
}

export interface ImagesStatus {
  /** When the registries were asked; none: not yet. */
  at?: string
  /** How often the agent asks them itself, hours. */
  every?: number
  error?: string
  items: ContainerImage[]
}

export interface ContainerImage {
  name: string
  image: string
  role?: 'node' | 'nginx' | 'panel'
  built?: string
  version?: string
  /** The registry has another image under the same tag. */
  new?: boolean
  /** It cannot be updated from here; note says why. */
  fixed?: boolean
  note?: string
}

/** The pending package updates in numbers; the list comes apart. */
export interface PackagesStatus {
  at: string
  /** When the server last fetched the package lists; none: never. */
  lists?: string
  total: number
  security?: number
  /** Updates apt keeps back: on hold, or another package would have to go. */
  held?: string[]
  error?: string
  /** The agent fetches the lists itself so often, in hours; none: it does not. */
  every?: number
  /** Repositories that did not answer the last time. */
  gone?: string[]
  /** Why the lists could not be fetched the last time. */
  failed?: string
}

export interface PackageUpdate {
  name: string
  from: string
  to: string
  security?: boolean
  /** node: restarts Docker; reboot: works only after a reboot. */
  effect?: 'node' | 'reboot'
  source?: string
}

/** The tuning for the RAM of the server, as in remnanode-tools optimize.sh. */
export interface OptimizePlan {
  memMb: number
  tier: number
  sockMax: number
  sockDef: number
  backlog: number
  synBacklog: number
  timeWait: number
  conntrack: number
  journalMb: number
  swapMb?: number
  rps?: boolean
  budget?: number
  tcpMem?: string
  /** What the check of the server changed and why. */
  notes?: { what: string; why: string; changed?: boolean }[]
}

/** What a check of the server measured; speeds in bits a second. */
export interface Probe {
  at: string
  optimized?: boolean
  congestion?: string
  cpu?: { aesCore: number; aesAll: number; chacha: number; steal: number }
  disk?: { writeBps: number; syncMs: number }
  net?: { down: number; up: number; rttMs: number; capped?: boolean; error?: string }
  clients?: { conns: number; rttMs: number; rtt90Ms: number; retrans: number; sndLimited: number }
  kernel?: {
    uptime: number
    retrans: number
    listenDrops: number
    softnetDrops: number
    squeezed: number
    conntrackDrops: number
    conntrackPeak: number
    memPressure: number
  }
}

/** How well-known sites open from the server; times in milliseconds. */
export interface SitesCheck {
  at: string
  sites: SiteResult[]
  speeds?: { id: string; name: string; bps?: number; rttMs?: number; error?: string }[]
}

export interface SiteResult {
  id: string
  name: string
  group: string
  state: 'ok' | 'refused' | 'down'
  dnsMs?: number
  connMs?: number
  worstMs?: number
  tlsMs?: number
  firstMs?: number
  tries?: number
  lost?: number
  status?: number
  note?: string
}

/** Which country the sources take the server's address for. */
export interface RegionCheck {
  at: string
  ipv4?: string
  ipv6?: string
  list: RegionItem[]
}

export interface RegionItem {
  id: string
  name: string
  base?: boolean
  v4?: string
  v6?: string
  note?: string
  bad?: boolean
}

export interface SSHStatus {
  hardened?: boolean
  foreign?: boolean
  noInclude?: boolean
  ports?: number[]
  managedPorts?: number[]
  portsFrom?: string
  passwordAuth?: boolean
  rootLogin?: string
  keyUsers?: string[]
  /** The agent can add a key from the panel. */
  canAddKey?: boolean
  socket?: boolean
  note?: string
}

export interface SystemStatus {
  virt?: string
  container?: boolean
  optimized?: boolean
  sysctlOk?: number
  sysctlTotal?: number
  sysctlBad?: string[]
  /** The check of these values after the last reboot. */
  kept?: { boot: string; at: string; fixed?: string[] }
  ipv6?: IPv6Status
  optForeign?: boolean
  congestion?: string
  qdisc?: string
  rps?: boolean
  plan?: OptimizePlan
  /** The kernel values the plan is about, as they are now. */
  now?: Record<string, string>
  probe?: Probe
  /** The last check made before the optimization. */
  before?: Probe
  /** The agent can check sites and the region. */
  checks?: boolean
  sites?: SitesCheck
  region?: RegionCheck
  ssh?: SSHStatus
  updates?: 'agent' | 'os'
  rebootRequired?: boolean
  memory?: MemoryStatus
  /** CrowdSec runs without the agent's tuning (memory, CPU on one core). */
  crowdsecUntuned?: boolean
}

export interface IPv6Status {
  /** partial: turned off, but on again on `live`; kernel: ipv6.disable=1. */
  state: 'on' | 'off' | 'partial' | 'kernel'
  live?: string[]
  addrs?: string[]
  /** The agent turned it off. */
  ours?: boolean
  /** remnanode-tools turned it off. */
  foreign?: boolean
  noLoopback?: boolean
  /** /etc/network/interfaces still has inet6: networking.service fails at boot. */
  broken?: boolean
}

export interface MemoryStatus {
  total: number
  available: number
  cache: number
  kernel: number
  top?: { name: string; rss: number; n: number }[]
}

export interface CleanupSpec {
  packages?: boolean
  docker?: boolean
  caches?: boolean
}

export interface OptimizeSpec {
  rollback?: boolean
  swap?: boolean
}

export interface SSHSpec {
  rollback?: boolean
  keyOnly?: boolean
  /** A public key for authorized_keys of keyUser. */
  addKey?: string
  keyUser?: string
  ports?: number[]
}

/** The node software as the agent sees it. */
export interface RemnanodeStatus {
  installed: boolean
  byAgent?: boolean
  base?: string
  domain?: string
  image?: string
  state?: string
  restarts?: number
  startedAt?: string
  proxy?: string
  core?: string
  stealth?: boolean
  docker?: string
  note?: string
  /** The agent can put a new node in place of one it did not make. */
  canReplace?: boolean
  /** The core fork is mounted over the one of the image, and the agent can change it. */
  customCore?: boolean
  /** How the agent installed the node; agents since 1.2.7. */
  setup?: {
    image?: string
    version: string
    nodePort: number
    stub: InstallSpec['stub']
    /** Not known for a node installed before 1.2.7, as uniquify and logDays. */
    template?: string
    uniquify?: boolean
    service?: string
    appPort?: number
    xhttpPath: string
    grpcPath: string
    core?: boolean
    logs?: boolean
    logDays?: number
    firewall?: boolean
  }
}

export type JobKind = 'install' | 'restart' | 'update' | 'core' | 'logs' | 'crowdsec' | 'optimize' | 'probe' | 'ssh' | 'updates' | 'cleanup' | 'ipv6' | 'packages' | 'images' | 'agent'

export interface JobStep {
  name: string
  title: string
  status: 'wait' | 'run' | 'ok' | 'fail' | 'skip'
  note?: string
  started?: string
  ended?: string
}

export interface JobState {
  id: string
  kind: JobKind
  status: 'running' | 'done' | 'failed'
  steps: JobStep[]
  error?: string
  output?: string
  started: string
  finished?: string
}

export interface InstallSpec {
  domain: string
  certId: string
  /** An id of InstallOptions.images; empty: the official one. */
  image?: string
  version: string
  nodePort: number
  stealth?: boolean
  baseName?: string
  stub: 'none' | 'static' | 'service'
  template?: string
  uniquify?: boolean
  service?: string
  appPort?: number
  xhttpPath: string
  grpcPath: string
  core?: boolean
  coreTag?: string
  logs?: boolean
  logDays?: number
  firewall?: boolean
  panelIps?: string[]
  replace?: boolean
}

export interface NodeJob {
  id: string
  node: string
  kind: JobKind
  install?: InstallSpec
  optimize?: OptimizeSpec
  ssh?: SSHSpec
  updates?: { off?: boolean }
  cleanup?: CleanupSpec
  ipv6?: { off?: boolean }
  packages?: { names?: string[] }
  images?: { names?: string[] }
  status: 'queued' | 'running' | 'done' | 'failed'
  state?: JobState
  createdAt: string
  updatedAt: string
}

export interface InstallOptions {
  images: { id: string; image: string; versions: string[] }[]
  /** Releases of the core fork, newest first; empty when GitHub does not answer. */
  coreTags: string[]
  services: { name: string; image: string; port: number; note: string }[]
  templates: string[]
  templatesError?: string
  stealthNames: string[]
  certs: { id: string; name: string; domains: string[]; notAfter: string; staging?: boolean }[]
  settings: { secretKeySet: boolean; panelIps: string[]; nodePort: number }
  defaults: { xhttpPath: string; grpcPath: string; appPort: number; logDays: number }
  repos: { core: string; templates: string; legiz: string }
  mode: NodeMode
  online: boolean
}

export interface GuardStatus {
  table?: string
  lists?: string[]
  note?: string
  /** The agent runs the panel's protection; applied/pending are spec versions. */
  managed?: boolean
  applied?: string
  pending?: string
  error?: string
  /** remnanode-tools protects this server. */
  foreign?: boolean
}

export interface GuardSettings {
  features: string[]
  banTime: string
  sshRate: number
  scanRate: number
  synRate: number
  connLimit: number
  whitelist: string[]
  local: string[]
  exclude: string[]
  everyHours: number
}

export interface BlockList {
  id: string
  name: string
  group: 'russia' | 'reputation' | 'own'
  urls: string[]
  enabled: boolean
  builtin?: boolean
  /** The chosen one of `levels`, which go from the most careful to the strictest. */
  level?: number
  levels?: number[]
  /** The level its addresses are of: they stay until the chosen one is downloaded. */
  got?: number
  updated?: string
  v4: number
  v6: number
  version?: string
  status?: 'ok' | 'fail'
  error?: string
  /** Did not come directly, was downloaded through the proxy. */
  proxied?: boolean
}

/** CrowdSec on a node, as its agent sees it. */
export interface CrowdSecStatus {
  /** The agent reads it. */
  ready: boolean
  note?: string
  alerts?: boolean
  alertsNote?: string
  /** The rest comes from agents of 1.1.1 on. */
  installed?: boolean
  version?: string
  scope?: 'ssh' | 'all'
  bouncer?: boolean
  nginx?: boolean
  collections?: string[]
  /** Addresses of the community blocklist on the server. */
  community?: number
  lists?: { name: string; count: number }[]
  enrolled?: boolean
  enrollPending?: boolean
  plan?: string
  /** Being set up or just restarted: no failure yet. */
  settling?: boolean
}

export interface GuardPage {
  settings: GuardSettings
  lists: BlockList[]
  updating: boolean
  nodes: { id: string; name: string; online: boolean; mode: NodeMode; protect: boolean; guard?: GuardStatus; want?: string; crowdsec?: CrowdSecStatus }[]
  version: string
  panelIps: string[]
  features: string[]
}

/** A place on a node for certificates; the agent defines the list. */
export interface NodeTarget {
  name: string
  title: string
  path: string
  ready: boolean
  note?: string
}

/** One sample from the agent; rates are per second. */
export interface NodeMetrics {
  at: string
  cpu: number
  load: [number, number, number]
  memUsed: number
  memTotal: number
  swapUsed: number
  swapTotal: number
  diskUsed: number
  diskTotal: number
  rxBps: number
  txBps: number
  rxPps: number
  txPps: number
  conntrack: number
  conntrackMax: number
  tcpEstab: number
  synCookies: number
  listenDrops: number
  /** Accepted TCP connections; datagrams received, and those to closed ports. */
  newConns?: number
  udpIn?: number
  udpClosed?: number
  /** Packets per second the nftables guard dropped, by counter name. */
  guard?: Record<string, number>
  /** What the node's nginx served: requests a second (refused too) and open connections. */
  http?: { req: number; conns: number }
  /** CPU time by kind, percent of all cores; irq includes softirq. */
  cpuParts?: { user: number; nice?: number; system: number; iowait?: number; irq?: number; steal?: number }
  /** Busy percent of each core. */
  cores?: number[]
  /** Page cache and buffers: not in memUsed, the kernel gives it back at once. */
  memCache?: number
  /** Bytes a second read from and written to the whole disks. */
  diskRead?: number
  diskWrite?: number
  /** Bytes a second of each physical interface. */
  ifaces?: Record<string, { rx: number; tx: number }>
  /** The highest samples behind an average, where one was higher; zeros are left out. */
  peak?: {
    cpu?: number
    memUsed?: number
    rxBps?: number
    txBps?: number
    diskRead?: number
    diskWrite?: number
    tcpEstab?: number
    conntrack?: number
    /** Requests a second; packets a second dropped by the protection and by the block lists. */
    http?: number
    guard?: number
    lists?: number
  }
}

/** An attack the panel saw in the samples of a node; peaks a second, bytes for rxBps. */
export interface NodeAttack {
  start: string
  end?: string
  kinds: string[]
  rxPps: number
  rxBps: number
  dropped: number
  /** Percent. */
  conntrack: number
  cpu: number
  /** The whole measured channel was taken. */
  full?: boolean
}

/** A time the server was cut off or stood still. */
export interface NodeBreak {
  from: string
  to: string
  kind: 'net' | 'stall' | 'reboot'
}

export interface NodeBreaks {
  /** When the agent began to look after the connection. */
  since?: string
  /** The newest first. */
  list: NodeBreak[]
}

export interface NodeView {
  id: string
  name: string
  createdAt: string
  /** When an agent last took this node. */
  joinedAt: string
  lastSeen?: string
  ip?: string
  online: boolean
  /** The agent is on the panel's server and reports from inside it. */
  direct?: boolean
  /** The panel has just started and waits for this node. */
  waiting?: boolean
  info: NodeInfo
  latest?: NodeMetrics
  /** The attack going on now. */
  attack?: NodeAttack
  protect?: boolean
  /** 'watch': the node counts torrents, 'block': it also cuts them off. */
  torrent?: string
  /** A name the panel pointed at the node (A record), and the address. */
  domain?: string
  domainIp?: string
  /** An average a minute for the last hour (only in the list): percent, percent, bytes a second. */
  spark?: { cpu: number[]; mem: number[]; net: number[] }
}

/** A deleted node the panel still remembers. */
export interface KeptNode {
  id: string
  name: string
  ip?: string
  deletedAt: string
  until: string
}

export interface NodeList {
  nodes: NodeView[]
  kept: KeptNode[]
  agent: { builds: string[]; version: string }
}

/** What may become of an agent when all are updated. */
export type AgentState = 'ready' | 'failed' | 'queued' | 'running' | 'restart' | 'done' | 'busy' | 'waiting' | 'offline' | 'observe' | 'nobuild'

export interface AgentRow {
  node: string
  name: string
  /** The version on the node. */
  agent: string
  state: AgentState
  step?: string
  done: number
  total: number
  error?: string
}

export interface AgentRows {
  version: string
  nodes: AgentRow[]
}

export interface NodeCode {
  code: string
  expiresAt: string
  /** The panel's clock when the code was made. */
  now: string
  command: string
  panel: string
}

export interface NodeHistory {
  samples: NodeMetrics[]
  /** Only what came after the sample asked about. */
  after?: boolean
  /** Seconds between samples. */
  step: number
}

/** Samples of every second, as they come. */
export interface NodeLive {
  samples: NodeMetrics[]
  /** The ordinary ones of the same time: they fill in where there are none of a second. */
  usual?: NodeMetrics[]
  /** The agent sends them already. */
  ready: boolean
  /** The agent of this node cannot do it. */
  old?: boolean
}

export interface NodeContainer {
  name: string
  image: string
  state: string
  status?: string
  created?: string
  /** Percent of one core. */
  cpu: number
  mem: number
  role?: 'node' | 'nginx'
}

export interface ContainerLine {
  at?: string
  err?: boolean
  text: string
}

export interface NodeSettings {
  secretKeySet: boolean
  secretKeyHint?: string
  panelIps: string[]
  nodePort: number
  updatedAt?: string
}

// ---- certificates -------------------------------------------------------------

export interface DNSField {
  key: string
  label: string
  hint?: string
  secret?: boolean
  multiline?: boolean
}

export interface DNSProvider {
  id: string
  name: string
  fields: DNSField[]
}

export interface DNSAccount {
  id: string
  name: string
  provider: string
  providerName: string
  hint?: string
  createdAt: string
  certs: number
}

export interface CertDeploy {
  node: string
  target: string
  fingerprint?: string
  error?: string
  at?: string
  state: 'ok' | 'waiting' | 'error' | 'none'
}

export interface CertIssued {
  fingerprint: string
  serial: string
  issuer: string
  domains: string[]
  notBefore: string
  notAfter: string
  issuedAt: string
  staging?: boolean
  outdated?: boolean
}

export type CertStatus = 'issuing' | 'pending' | 'ok' | 'error' | 'expired'

export interface Cert {
  id: string
  name: string
  domains: string[]
  account: string
  keyType: 'ec256' | 'rsa2048'
  createdAt: string
  updatedAt: string
  status: CertStatus
  step?: string
  error?: string
  nextAttempt?: string
  renewAt?: string
  issued?: CertIssued
  deploy: CertDeploy[]
}

export interface CertSettings {
  email: string
  staging: boolean
}

export interface CertsPage {
  certs: Cert[]
  accounts: DNSAccount[]
  providers: DNSProvider[]
  settings: CertSettings
  customCA: boolean
}

export interface CertInput {
  name: string
  domains: string[]
  account: string
  keyType: string
  deploy: { node: string; target: string }[]
}

// ---- node logs ------------------------------------------------------------------

export interface XrayUserRow {
  user: string
  conns: number
  ips: number
  hosts: number
  /** Connections to Russian addresses that went through. */
  ru?: number
  nodes: string[]
  first: string
  last: string
  /** Where it connected from, the latest first; at most 50 of them. */
  addrs: ClientAddr[]
}

/** An address of a client, and how it was used. */
export interface ClientAddr {
  ip: string
  conns: number
  nodes?: string[]
  last: string
}

/** A client at a site or an address, as long as it was there without a pause. */
export interface Visit extends AddrInfo {
  user: string
  key: string
  /** The readable name when the key is punycode. */
  title?: string
  /** The key is a name, not an address. */
  site: boolean
  /** The address the client came from last, and how many there were. */
  ip?: string
  ips: number
  /** The last one first. */
  nodes: string[]
  first: string
  last: string
  conns: number
  ru?: RuWhy
  /** Xray let nothing of it through. */
  blocked?: boolean
  /** The times come from an hour told as one. */
  hourly?: boolean
  /** An old agent does not tell the time. */
  rough?: boolean
}

/** One name of a visit, from one address, through one node, in five minutes. */
export interface VisitRow {
  at: string
  host: string
  port?: number
  out?: string
  ip?: string
  node: string
  conns: number
  /** no time was told: `at` is the end of the window */
  rough?: boolean
}

/** A page of a list, and how long the whole list is. */
export interface Paged<T> {
  rows: T[]
  total: number
}

/** Why a destination is Russian: its zone, the list of domains, the owner's network, the place. */
export type RuWhy = 'zone' | 'list' | 'as' | 'geo'

export interface RuReport {
  last?: string
  conns: number
  users: number
  sites: number
  ips: number
  nodes: string[]
  top: { name: string; title?: string; why: RuWhy; conns: number }[]
}

export interface RuWatch {
  on: boolean
  /** The IP databases are there: networks are recognised too. */
  owners: boolean
  domains: number
  own: boolean
  /** The servers where nothing counts as Russian. */
  free?: string[]
  skipped?: string[]
  report?: RuReport
}

export interface AddrInfo {
  asn?: number
  org?: string
  country?: string
  countryName?: string
  city?: string
}

/** One destination: a site, an address or a network owner. */
export interface DestRow extends AddrInfo {
  key: string
  /** The readable name when the key is punycode. */
  title?: string
  conns: number
  users: number
  /** Subdomains of a site or addresses of a network. */
  names: number
  ports?: number[]
  /** The outbounds Xray sent it to. */
  outs?: string[]
  nodes: string[]
  first: string
  last: string
  spark: number[]
  ru?: RuWhy
  /** Connections to its Russian addresses that Xray did not block. */
  ruConns?: number
}

export interface DestReport {
  rows: DestRow[]
  total: number
  conns: number
  sites: number
  ips: number
  nets: number
}

export interface DestPart extends AddrInfo {
  name: string
  conns: number
  users?: number
  ports?: number[]
  last: string
  ru?: RuWhy
  /** A client: the addresses it went there from, and connections whose address an old agent did not tell. */
  addrs?: ClientAddr[]
  unsure?: number
}

export interface DestDetail {
  row: DestRow
  names: DestPart[]
  userList: DestPart[]
  moreNames?: number
  moreUsers?: number
}

export interface XrayIPRow {
  ip: string
  conns: number
  nodes?: string[]
  last: string
}

export interface XrayReport {
  from: string
  to: string
  conns: number
  users: number
  ips: number
  rejected: number
  /** How many addresses were refused. */
  rejectIps: number
  dropped: number
  timeline: { at: string; conns: number; users: number }[]
  /** Seconds per timeline point. */
  step: number
}

export interface LogLine {
  at: string
  level: 'error' | 'warning'
  text: string
  node: string
}

export interface Decision {
  id: number
  value: string
  scope: string
  type: string
  origin: string
  scenario: string
  until: string
  node: string
  seen: string
  ended?: string
  /** What the ban closes: every port, or only SSH (the "SSH only" scope of CrowdSec). */
  ports?: 'all' | 'ssh'
  /** A client connected from this address not long before. */
  client?: { user: string; node: string; last: string }
}

export interface DecisionReport {
  active: number
  /** Bans in force that hold addresses of clients. */
  clients: number
  total: number
  items: Decision[]
  scenarios: { name: string; count: number }[]
  nodes: { name: string; count: number }[]
  /** node → addresses its agent has yet to lift */
  unbanning?: Record<string, string[]>
}

export interface Count {
  name: string
  count: number
}

export interface AlertDetail {
  k: string
  v: string
  n: number
}

/** A CrowdSec alert: a scenario fired for an address on a node. */
export interface Alert {
  id: number
  scenario: string
  value: string
  scope?: string
  asn?: string
  asName?: string
  country?: string
  events: number
  start: string
  stop: string
  decision?: string
  /** Seconds. */
  decisionFor?: number
  simulated?: boolean
  details?: AlertDetail[]
  node: string
}

export interface AlertReport {
  total: number
  events: number
  sources: number
  banned: number
  items: Alert[]
  scenarios: Count[]
  nodes: Count[]
  topIps: Count[]
  timeline: { at: string; n: number }[]
  /** Seconds per timeline bar. */
  step: number
}

export interface AlertsPage {
  report: AlertReport
  countries: Count[]
  keepDays: number
}

/** An address in a set of the nftables guard: a ban or a block list hit. */
export interface GuardRecord {
  node: string
  kind: string
  ip: string
  first: string
  until?: string
  seen: string
  ended?: string
}

/** An address that hit a block list. */
export interface ListHit extends GuardRecord {
  /** The client that came from there lately. */
  client?: { user: string; node: string; last: string }
  /** An exception lets it through since. */
  passed?: boolean
}

export interface BlockListsPage {
  report: {
    lists: { id: string; ips: number; nodes: Count[]; last: string }[]
    items: ListHit[]
    total: number
    /** How many addresses of clients are among them. */
    clients: number
  }
  /** Drops by counter: packets per second now, packets over countersSpan seconds. */
  counters: { name: string; now: number; total: number }[]
  countersSpan: number
  nodes: { id: string; name: string; guard?: GuardStatus }[]
}

/** Map layers, apart as the data is: CrowdSec decisions, nftables bans,
 * block list addresses that actually knocked, Xray clients. */
export type MapKind = 'crowdsec' | 'guard' | 'list' | 'client' | 'out'

/** A place unwanted traffic came from over the heat days. */
export interface HeatCell {
  lat: number
  lon: number
  place: string
  exact?: boolean
  ips: number
  events: number
  nodes: number
  top: string
  kinds: Partial<Record<MapKind, number>>
}

/** The look of the map and what it may cost the browser. */
export interface MapVisual {
  nightLights: boolean
  atmosphere: boolean
  spin: boolean
  spinSpeed: 1 | 2 | 3
  arcs: boolean
  heat: boolean
  heatDays: 1 | 7 | 30
  iss: boolean
  glow: number
  maxBursts: number
  economy: boolean
  /** The look of the lights on arcs; missing: comet. */
  tracer?: Tracer
  /** The same for Xray clients (missing: flow) and outgoing connections (wave). */
  clientTracer?: Tracer
  outTracer?: Tracer
  /** Colours of the layers, "#rrggbb"; missing ones are the panel's own. */
  colors?: Partial<Record<MapKind, string>>
  /** Rare sights: a rocket launch, meteors, storms, a comet. */
  events?: boolean
  /** The living Earth: the land in its own colours; missing: graphite. */
  landColor?: boolean
  /** Borders of countries, their names, the names of cities. */
  borders?: boolean
  countries?: boolean
  cities?: boolean
}

export type Tracer = 'comet' | 'pulse' | 'dash' | 'beam' | 'flow' | 'wave'

export interface MapNode {
  id: string
  name: string
  online: boolean
  lat: number
  lon: number
  place?: string
  placed: boolean
}

export interface MapPoint {
  kind: MapKind
  /** The node it hit most; nodes: all of them, busiest first. */
  node: string
  nodes: Count[]
  lat: number
  lon: number
  place: string
  exact?: boolean
  n: number
  ips: number
  users?: number
  top: string
  /** The busiest addresses there, top first (only when there are several). */
  addrs?: Count[]
  labels?: Count[]
  last: string
}

export interface MapEvent {
  kind: MapKind
  node: string
  ip: string
  label: string
  lat: number
  lon: number
  place: string
  at: string
}

export interface MapData {
  nodes: MapNode[]
  points: MapPoint[]
  recent: MapEvent[]
  /** All events of the live window; recent lists the newest of them. */
  recentTotal?: number
  /** recentTotal by kind. */
  recentKinds?: Partial<Record<MapKind, number>>
  totals: Partial<Record<MapKind, number>>
  unplaced: number
  geo: 'city' | 'country' | 'off'
  from: string
  to: string
  /** The live window in minutes (0: the whole period). */
  live: number
  /** Seconds a source counts as active: arcs and the feed. */
  recentFor: number
  /** The same for what the nodes connect to themselves: it ages sooner. */
  outFor?: number
  heat: HeatCell[]
}

/** Settings of the map page, kept by the panel. */
export interface MapSettings {
  liveOnly: boolean
  liveMinutes: number
  visual: MapVisual
}

/** One block list's word on a node's address or domain. */
export interface ReputationResult {
  id: string
  name: string
  kind: 'ip' | 'domain'
  about: string
  /** How much a listing here hurts the score. */
  weight: number
  info?: boolean
  delist: string
  status: 'clean' | 'listed' | 'unknown'
  what?: string
  note?: string
  via?: string
}

export interface ReputationReport {
  ip?: string
  domain?: string
  at: string
  results: ReputationResult[]
}

/** All nodes together over a period (GET nodes/fleet). */
export interface FleetHistory {
  /** Seconds between points. */
  step: number
  points: {
    at: string
    /** How many nodes the point is made of. */
    nodes: number
    rx: number
    tx: number
    /** Bytes that went through meanwhile. */
    rxSum: number
    txSum: number
    conns: number
    cpu: number
    cpuMax: number
    dropped: number
    /** The period at hand: not all of its samples are here yet. */
    open?: boolean
  }[]
  nodes: Record<string, FleetNode>
  /** The first moment the panel remembers. */
  since?: string
}

/** What one node did over the period: bytes of all of it, averages and the highest points. */
export interface FleetNode {
  rx: number
  tx: number
  cpu: number
  cpuMax: number
  /** Both ways, bytes a second. */
  rate: number
  rateMax: number
  conns: number
  connsMax: number
  /** What the protection threw away, packets a second. */
  dropped: number
  droppedMax: number
}
