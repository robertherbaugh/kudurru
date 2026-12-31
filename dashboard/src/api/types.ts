// Wire types for /api/v1 (dev-docs/design-record.md §10).
//
// Routes served by huma alias the generated schemas of api/openapi.json
// (`bun run gen:api` writes src/api/generated.ts); the aliases narrow a
// few `string` fields to their enums. Objects mirror api/v1alpha1 and the
// stats and query-log types internal/querylog/sqlitelog, field for field.
// The forwarded /auth/* and /iam/* routes are hand-written from
// internal/auth/stack (routes.go, iam.go) because their OpenAPI
// documentation did not match the handlers; regenerate and alias them once
// it does. Nothing outside this file names a generated schema.
import type { components } from './generated';

type S = components['schemas'];

// DHCPv4 setup is node-local on SQLite (quorum management writes route to its
// leader); in Kubernetes mode scopes are cluster-wide DHCPScope objects and
// every replica answers the DHCP API identically.
export type DHCPFailover = S['DHCPFailover'];
export type DHCPPoolOptions = S['DHCPPoolOptions'];
export type DHCPReservation = S['DHCPReservation'];
export type DHCPScopeSummary = S['DHCPScopeSummary'];
export type DHCPStatus = S['DHCPStatus'];
export type DHCPConfig = S['DHCPConfig'];
export type DHCPLease = S['DHCPLease'];
export type DHCPLeases = S['DHCPLeases'];
export type DHCPImportResult = S['DHCPImportResult'];
export type DHCPExport = S['DHCPExport'];
export type DHCPSetup = S['DHCPSetup'];
export type DHCPSetupScope = S['DHCPSetupScope'];
export type DHCPSetupRequest = S['DHCPSetupRequest'];
export type DHCPInterfaces = S['DHCPInterfaces'];

// ---------------------------------------------------------------------------
// Envelopes and errors

/** Every error body: {error:{key,message,hint}, took_ms}. */
export interface ApiErrorBody {
  error: {
    key: string;
    message: string;
    hint?: string | MissingPermission | Record<string, unknown>;
    /** The paths a 400 invalid failed on (settings: "upstreams.groups.corp.strategy"). */
    fields?: string[];
    /** Every refused object when there are several (zone delete managed_by, zone_not_empty). */
    objects?: ObjectOwner[];
  };
  took_ms?: number;
}

/** The hint of a 403 "forbidden" error. */
export interface MissingPermission {
  missing: { resource: string; verb: string; scope: string };
}

/** List envelope: {items, continue, took_ms}. */
export interface ListEnvelope<T> {
  items: T[];
  continue?: string;
  took_ms?: number;
}

/** Multi-node scope stamped on every stats and query-log response. */
export interface ScopeInfo {
  scope: 'node' | 'cluster';
  nodes: { name: string; ok: boolean; took_ms: number; error?: string }[];
  partial: boolean;
  /** "central" when the central database answered (D161). */
  source?: 'central';
}

// ---------------------------------------------------------------------------
// Objects (api/v1alpha1)

export interface ObjectMeta {
  name: string;
  namespace?: string;
  uid?: string;
  resourceVersion?: string;
  generation?: number;
  creationTimestamp?: string;
  labels?: Record<string, string>;
  annotations?: Record<string, string>;
}

export interface Condition {
  type: string;
  status: 'True' | 'False' | 'Unknown';
  reason?: string;
  message?: string;
  lastTransitionTime?: string;
  observedGeneration?: number;
}

export interface KObject<K extends string, S, St> {
  apiVersion: 'kudurru.io/v1alpha1';
  kind: K;
  metadata: ObjectMeta;
  spec: S;
  status?: St;
}

export type ZoneType = 'primary' | 'forward' | 'secondary' | 'stub' | 'external' | 'catalog' | 'secondaryCatalog';
export type AccessMode =
  | 'deny'
  | 'allow'
  | 'allowOnlyPrivate'
  | 'allowOnlyZoneNameServers'
  | 'useNetworkACL'
  | 'zoneNameServersAndACL';
export type NotifyMode = 'none' | 'zoneNameServers' | 'specified' | 'both';

export interface DNSZoneSpec {
  zoneName: string;
  type: ZoneType;
  soa?: { mname?: string; rname?: string; refresh?: number; retry?: number; expire?: number; minimum?: number };
  nameservers?: string[];
  defaultTTL?: number;
  policy?: {
    queryAccess?: AccessMode;
    queryACL?: string[];
    zoneTransfer?: AccessMode;
    transferACL?: string[];
    transferTSIGKeyRefs?: string[];
    notify?: NotifyMode;
    notifyTargets?: string[];
    notifyTSIGKeyRef?: string;
    notifySource?: string;
    update?: AccessMode;
  };
  forward?: { upstreamGroup?: string; dnssecValidation?: boolean };
  /** Online signing (D403: client-group views are not served in a signed zone). */
  dnssec?: { enabled?: boolean; algorithm?: string };
  fallback?: { upstreamGroup?: string };
  secondary?: { primaries: string[]; tsigKeyRef?: string; transferProtocol?: 'tcp' | 'tls' };
  stub?: { nameservers: string[] };
  recordSetSelector?: { namespaces?: string[] };
}

export interface DNSZoneStatus {
  observedGeneration?: number;
  serial?: number;
  contentHash?: string;
  recordCount?: number;
  nameserverAddresses?: string[];
  conditions?: Condition[];
}

export type DNSZone = KObject<'DNSZone', DNSZoneSpec, DNSZoneStatus>;

/** kudurru extension block of an Endpoint (D28). */
export interface EndpointExt {
  comment?: string;
  disabled?: boolean;
  expiresAt?: string;
  view?: string;
}

/** external-dns Endpoint superset. */
export interface Endpoint {
  dnsName: string;
  recordType: string;
  targets: string[];
  recordTTL?: number;
  setIdentifier?: string;
  labels?: Record<string, string>;
  providerSpecific?: { name: string; value: string }[];
  kudurru?: EndpointExt;
}

export interface DNSRecordSetSpec {
  zoneRef: { name: string; namespace?: string };
  endpoints: Endpoint[];
}

export type DNSRecordSet = KObject<
  'DNSRecordSet',
  DNSRecordSetSpec,
  { observedGeneration?: number; names?: number; conditions?: Condition[] }
>;

/** rpz only with an rpz block (an RPZ feed source); the others for url, inline and configMap sources. */
export type ListFormat = 'auto' | 'hosts' | 'domains' | 'adblock' | 'regex' | 'rpz';
/** blockPage answers A/AAAA with the block-page address (ux-plan C5). */
export type BlockResponse = 'nxdomain' | 'zeroIP' | 'refused' | 'customIP' | 'blockPage';

export interface ListSource {
  url?: string;
  inline?: string[];
  configMapRef?: { name: string; namespace?: string };
  format?: ListFormat;
  name?: string;
  /** Hosts and plain-domain entries also match their subdomains. */
  subdomains?: boolean;
  /** false: not fetched or compiled, cache kept (ux-plan C2); omitted = true. */
  enabled?: boolean;
  /** Structured entries (the dashboard's allow and deny lists ui-*); exclusive with url, inline and configMapRef. */
  entries?: ListSourceEntry[];
  /** Normalized rules of this url, configMap or inline source that are switched off; for an RPZ feed, absolute policy owner names. */
  exclude?: string[];
  /** A response policy zone each node transfers itself (AXFR/IXFR, api/v1alpha1 RPZSource); requires format rpz and a block list. */
  rpz?: RPZSource;
}

/** api/v1alpha1 RPZSource: a policy zone transferred from its primaries, never secret material. */
export interface RPZSource {
  /** The non-root absolute policy-zone origin. */
  zoneName: string;
  /** Tried in order (host or host:port, [IPv6]:port), 1 to 32. */
  primaries: string[];
  /** tcp (the default) or tls. */
  transferProtocol?: 'tcp' | 'tls';
  /** A stored or file TSIG key name. */
  tsigKeyRef?: string;
}

export interface BlockListSpec {
  /** Restrict to captured winning groups in this list's namespace. */
  clientGroupRefs?: string[];
  mode?: 'block' | 'allow';
  sources: ListSource[];
  refreshInterval?: string;
  response?: BlockResponse;
  customIP?: { v4?: string; v6?: string };
}

export interface SourceStatus {
  name: string;
  digest?: string;
  etag?: string;
  entries?: number;
  invalid?: number;
  lastFetched?: string;
  error?: string;
  /** false for a disabled source (ux-plan C2). */
  enabled?: boolean;
  /** Entries of the source switched off (exclude[] hits, or entries[] with enabled: false). */
  excluded?: number;
  /** exclude[] values that match no entry of the current body (at most 50). */
  staleExcludes?: string[];
}

export interface BlockListStatus {
  observedGeneration?: number;
  entries?: number;
  ruleCount?: number;
  invalid?: number;
  /** Valid rules parsed but not applied ($important, $badfilter, mid-pattern wildcards, hosts rewrites). */
  unsupported?: number;
  lastFetched?: string;
  sources?: SourceStatus[];
  conditions?: Condition[];
}

export type BlockList = KObject<'BlockList', BlockListSpec, BlockListStatus>;

export interface ClientMatcher {
  ip?: string;
  cidr?: string;
  mac?: string;
  clientID?: string;
  hostname?: string;
  nameGlob?: string;
  name?: string;
  comment?: string;
}

export type ClientGroup = KObject<
  'ClientGroup',
  { clients?: ClientMatcher[]; rateLimitExempt?: boolean; sources?: { integrationRef?: { name: string; namespace?: string } }; devices?: GroupDevices },
  { observedGeneration?: number; members?: number; conditions?: Condition[] }
>;

export interface PolicySpec {
  clientGroupRefs?: string[];
  blockListRefs?: string[];
  allowListRefs?: string[];
  allowOnly?: boolean;
  schedule?: { weekdays?: string[]; start: string; end: string; tz?: string };
  upstreamGroup?: string;
  blockMode?: BlockResponse;
  blockTTL?: string;
  queryLog?: boolean;
  priority?: number;
  rewrites?: { name: string; type?: string; targets?: string[]; cname?: string }[];
  response?: { dns64Prefix?: string; filterAAAA?: boolean };
  /** Catalogue service IDs (GET /catalogue/services) blocked like a list. */
  blockedServices?: string[];
  /** Catalogue category IDs (GET /catalogue/categories): every service in them, including ones added later. */
  blockedCategories?: string[];
  /** Exceptions to blockedCategories (services of a blocked category this policy does not block). */
  allowedServices?: string[];
  safeSearch?: boolean;
  /** strict (default) or moderate; only YouTube has two levels. */
  safeSearchMode?: 'strict' | 'moderate';
}

export type Policy = KObject<'Policy', PolicySpec, { observedGeneration?: number; conditions?: Condition[] }>;

export type AnyObject = DNSZone | DNSRecordSet | BlockList | ClientGroup | Policy;

/** Lower-case plural resource names used by /objects/{kind}. */
export type ObjectKind = 'dnszones' | 'dnsrecordsets' | 'blocklists' | 'clientgroups' | 'policies';

/** Per-document result of POST /apply. */
export interface ApplyResult {
  kind: string;
  namespace?: string;
  name: string;
  result: 'created' | 'updated' | 'unchanged' | 'error';
  error?: string;
}

/** {processed:{success,errors}} returned by multi-add and batch routes. */
export interface Processed {
  processed: {
    success: { item: string }[];
    errors: { item: string; error: string }[];
  };
  took_ms?: number;
}

// ---------------------------------------------------------------------------
// Convenience views

/** GET /zones row and GET /zones/{zone} (internal/api zones.go). */
export type ZoneSummary = Omit<S['ZoneSummary'], 'type'> & {
  type: ZoneType;
  /** Transfer and NOTIFY state; not served yet, so the panel stays hidden. */
  transfer?: ZoneTransferStatus;
};

/** The responding node's secondary snapshot, independent of shared status. */
export type SecondaryRuntime = S['SecondaryRuntime'];

// RPZ feed state of the answering node (D391), GET /blocklists/_rpz and
// /blocklists/{namespace}/{name}/rpz. Every field is optional here: the
// dashboard renders what the node reports (a discarded copy, for example,
// carries no serial or counts) and never fills a field in itself.
type Loose<T> = { [K in keyof T]?: T[K] | undefined };
export type RPZFeedState = S['RPZFeed']['state'];
export type RPZFeedCounts = Loose<S['RPZFeedCounts']>;
export type RPZRuleCounts = Loose<S['RPZRuleCounts']>;
export type RPZIgnoredReason = Loose<S['RPZIgnoredReason']>;
export type RPZFeed = Loose<Omit<S['RPZFeed'], 'counts' | 'rules' | 'ignored' | 'state'>> & {
  /** pending, serving, expired or unavailable; a newer node may report another word. */
  state?: RPZFeedState | (string & {});
  counts?: RPZFeedCounts;
  rules?: RPZRuleCounts;
  ignored?: RPZIgnoredReason[] | null;
};
export interface RPZFeedList {
  items?: RPZFeed[] | null;
}
export type StubRuntime = S['StubRuntime'];

export interface ZoneTransferStatus {
  zoneTransfer: AccessMode;
  notify: NotifyMode;
  lastNotify?: { at: string; targets: string[]; ok: boolean; error?: string };
  lastTransfer?: { at: string; peer: string; kind: 'AXFR' | 'IXFR'; ok: boolean };
}

/**
 * GET /zones/{zone}/records: the rows and which list they are. desired: the
 * endpoints of the zone's record sets. served: what this node answers from
 * (the complete SQLite runtime); a served row names a record set only when
 * one live desired endpoint proves it (internal/api servedOwners).
 */
export interface ZoneRecordList extends ListEnvelope<ZoneRecord> {
  source: 'desired' | 'served';
}

/** GET /zones/{zone}/records row: one flattened endpoint. */
export interface ZoneRecord {
  recordSet: string;
  namespace?: string;
  dnsName: string;
  recordType: string;
  targets: string[];
  recordTTL?: number;
  setIdentifier?: string;
  kudurru?: EndpointExt;
  managedBy?: string;
}

/** Result of POST /zones/{zone}/import (all or nothing: a bad line is a 400). */
export type ZoneImportResult = S['ImportResult'];

/**
 * Result of DELETE /zones/{zone}: the record sets deleted with the zone, or
 * with dryRun what would be (D148). Refusals are 409 managed_by (with
 * error.objects) or default_zone; ZoneSummary.deleteRefusal predicts them.
 */
export type ZoneDeleteResult = S['ZoneDeleteResult'];

/** One object of error.objects (managed_by of a zone delete, zone_not_empty). */
export type ObjectOwner = S['ObjectOwner'];

// ---------------------------------------------------------------------------
// Auth (forwarded to internal/auth/stack; hand-written, see the header)

export type PrincipalKind = 'User' | 'ServiceAccount' | 'KubernetesServiceAccount' | 'LocalRoot' | 'Node';

/** GET /auth/me, and the answer of POST /auth/login and /auth/password. */
export interface Me {
  principal: {
    kind: PrincipalKind;
    id: string;
    name: string;
    groups: string[];
    /** How the request authenticated (cookie, token, ...). */
    auth?: string;
    authMethod?: string;
    provider?: string;
  };
  /** Effective grants in wire form ("admin", "zone-admin@zone:home-example-com"). */
  roles: string[];
  /** Cookie sessions echo it in X-Kudurru-CSRF. */
  csrf?: string;
  /** resource → verbs granted at cluster scope. */
  permissions: Record<string, string[]>;
  /** scope ("zone:home-example-com") → resource → verbs. */
  scopedPermissions?: Record<string, Record<string, string[]>>;
  /** A local user still on a generated or reset password. */
  mustChangePassword?: boolean;
  expiresAt?: string;
  idleExpiresAt?: string;
}

/** GET /auth/status (stack StatusResponse). */
export interface AuthStatus {
  /** False only when auth.localLogin is disabled. */
  localLogin: boolean;
  localLoginMode?: 'enabled' | 'admins-only' | 'disabled';
  providers: { id: string; displayName: string }[] | null;
  hasDefaultCredentials: boolean;
  session?: { idleTimeout: string; lifetime: string };
  /** "follower" on an enrolled SQLite follower, which offers local login only (D368). */
  role?: string;
  /** The primary, set together with role. */
  primary?: string;
  /** What account commands this driver offers (D387); absent on older servers, where both count as offered. */
  capabilities?: S['AuthCapabilities'];
}

/** Who owns a token (api/internalkinds TokenOwner). */
export interface TokenOwner {
  kind: 'User' | 'ServiceAccount';
  name: string;
  namespace?: string;
  id?: string;
  provider?: string;
  uid?: string;
}

/** GET /auth/tokens row (stack TokenInfo); never the secret. */
export interface ApiToken {
  id: string;
  description?: string;
  owner: TokenOwner;
  createdAt: string;
  /** null: the token never expires. */
  expiresAt: string | null;
  lastUsedAt?: string;
  lastUsedIP?: string;
  scopes?: string[];
}

/** Body of POST /auth/tokens (stack CreateTokenRequest; unknown fields are rejected). */
export interface CreateTokenRequest {
  description?: string;
  /** A Go duration ("720h"); empty means auth.tokens.maxLifetime or never. */
  expiresIn?: string;
  /** Grants in wire form ("viewer", "zone-admin@zone:home-example-com"). */
  scopes?: string[];
}

export interface CreatedToken extends ApiToken {
  /** The full kdr_<id>_<secret>; only returned once. */
  token: string;
}

/** Body of POST /auth/password (stack PasswordRequest). */
export type PasswordChangeRequest = S['PasswordChangeRequest'];

export type SessionRecordInfo = S['SessionRecordInfo'];

export type TOTPStatus = S['TOTPStatus'];
export type TOTPProofRequest = S['TOTPProofRequest'];
export type TOTPConfirmRequest = S['TOTPConfirmRequest'];
export type TOTPSetupResponse = S['TOTPSetupResponse'];
export type TOTPRecoverRequest = S['TOTPRecoverRequest'];

// ---------------------------------------------------------------------------
// Runtime

/** GET|POST /dns/blocking (internal/api runtime.go). */
export type BlockingCommandReceipt = S['BlockingCommandReceipt'];
export type BlockingCommandResult = BlockingState | BlockingCommandReceipt;

export interface BlockingState {
  blocking: boolean;
  /** Seconds left until blocking re-enables; absent when indefinite. */
  timer?: number;
  /** When blocking re-enables (RFC 3339). */
  until?: string;
  /** blocking.enabled from the settings; when false the toggle has no effect. */
  configured?: boolean;
  scope?: 'node' | 'cluster';
  node?: string;
}

export type DnsProto = NonNullable<S['DNSQueryRequest']['proto']>;
export type DnsQueryRequest = S['DNSQueryRequest'];
export type DnsFlags = S['DNSFlags'];

/** POST /dns/query: the sections are presentation lines (name ttl class type rdata, tab-separated). */
export type DnsQueryResult = Omit<S['DNSQueryResult'], 'status_class'> & { status_class: StatusClass };

// ---------------------------------------------------------------------------
// Stats (sqlitelog api.go)

export interface Window {
  from: string;
  until: string;
}

export interface Summary extends ScopeInfo, Window {
  queries: {
    total: number;
    blocked: number;
    percent_blocked: number;
    cached: number;
    forwarded: number;
    authoritative: number;
    dropped: number;
    other: number;
    unique_domains: number;
    qps_1m: number;
    qps_avg: number;
  };
  clients: { active: number; total: number };
  domains_on_lists: number;
  rcodes: Record<string, number>;
  protocols: Record<string, number>;
  types: Record<string, number>;
  latency: { avg_ms: number; p50_ms: number; p95_ms: number; p99_ms: number };
  approximate: boolean;
}

export interface TimeseriesPoint {
  ts: string;
  total: number;
  blocked: number;
  cached: number;
  forwarded: number;
  authoritative: number;
  other: number;
}

export interface Timeseries extends ScopeInfo, Window {
  step: number;
  points: TimeseriesPoint[];
  approximate: boolean;
}

export type TopDim = 'domains' | 'clients' | 'upstreams' | 'lists' | 'zones';

export interface TopItem {
  key: string;
  name?: string;
  group?: string;
  count: number;
  total: number;
  blocked: number;
  percent: number;
}

export interface TopResult extends ScopeInfo, Window {
  dim: TopDim;
  blocked: boolean;
  items: TopItem[];
  total_in_window: number;
  approximate: boolean;
  cutoff_rank?: number;
}

export interface UpstreamItem {
  addr: string;
  total: number;
  errors: number;
  timeouts: number;
  percent: number;
  avg_ms: number;
  p95_ms: number;
}

/** Health of one upstream server right now (GET /stats/upstreams servers[]). */
export type UpstreamServer = S['UpstreamServer'];

export interface UpstreamsResult extends ScopeInfo, Window {
  upstreams: UpstreamItem[] | null;
  /** Live health per configured server (not windowed). */
  servers: UpstreamServer[];
  approximate: boolean;
}

export interface ClientTimeseries extends ScopeInfo, Window {
  step: number;
  clients: { key: string; name?: string }[];
  /** counts[i] belongs to clients[i]; the last element is "other". */
  points: { ts: string; counts: number[] }[];
  approximate: boolean;
}

export interface BlockedItem {
  id: number;
  node: string;
  ts: string;
  domain: string;
  client: string;
  client_name?: string;
  list?: string;
  status: string;
}

export interface RecentBlocked extends ScopeInfo {
  items: BlockedItem[];
}

// ---------------------------------------------------------------------------
// Query log

export type StatusClass = 'permitted' | 'cached' | 'blocked' | 'error';

export interface QueryFlags {
  RD: boolean;
  DO: boolean;
  TC: boolean;
  AD: boolean;
  CD: boolean;
  Cached: boolean;
  Stale: boolean;
  Prefetch: boolean;
  ECS: boolean;
  Traceparent: boolean;
}

export interface QueryRow {
  id: number;
  ts: string;
  node: string;
  proto: string;
  client: { ip: string; name?: string; group?: string };
  domain: string;
  cname?: string;
  qtype: string;
  qclass: number;
  status: string;
  status_class: StatusClass;
  rcode: string;
  reply: { type: string; time_ms?: number; answer?: string };
  upstream?: string;
  zone?: string;
  list?: string;
  rule?: string;
  /** The deciding policy, "namespace/name" (ux-plan C3). */
  policy?: string;
  dnssec: string;
  ede?: number;
  ecs?: string;
  trace_id?: string;
  flags: QueryFlags;
}

export interface QueryFilter {
  client?: string;
  domain?: string;
  status?: string;
  status_class?: StatusClass | '';
  qtype?: string;
  upstream?: string;
  list?: string;
  zone?: string;
  /** The deciding policy, "namespace/name". */
  policy?: string;
  since?: string;
  until?: string;
  cursor?: string;
  limit?: number;
}

export interface QueriesPage extends ScopeInfo {
  queries: QueryRow[];
  cursor_next?: string;
  records_total: number;
  records_filtered: number;
  earliest_ts_disk?: string;
  earliest_ts_memory?: string;
}

/** GET /queries/suggestions?field= (internal/api/stats.go suggestionsInput). */
export type SuggestionField = 'domain' | 'client' | 'upstream' | 'list' | 'zone' | 'policy';

export interface Suggestions {
  field: SuggestionField;
  values: string[];
}

export interface QuerylogStatus {
  rows: number;
  db_bytes: number;
  wal_bytes: number;
  oldest_ts?: string;
  privacy: string;
  retention: { raw_seconds: number; max_db_bytes: number; rollup_1m: string; rollup_1h: string; rollup_1d: string };
  subscribers: number;
}

/** GET /querylog/sinks: the additional query-log sinks of the answering node (D371, D372). */
export type QuerylogSinks = S['QuerylogSinksBody'];
export type QuerylogSink = S['QuerylogSink'];

// Operator edge blocks (D388) ------------------------------------------------

export type EdgeBlock = S['EdgeBlock'];
export type EdgeBlockList = S['EdgeBlockList'];
export type EdgeBlockRequest = S['EdgeBlockRequest'];

// ---------------------------------------------------------------------------
// Settings and nodes

export type SettingType = 'string' | 'int' | 'bool' | 'duration' | 'bytes' | 'string[]' | 'list' | 'map';

/** One row of GET /settings/_schema (internal/config.Key plus the effective value). */
export type SettingKey = Omit<S['SettingKey'], 'type' | 'value'> & {
  type: SettingType;
  /** This server cannot accept API writes for the key. */
  readOnly?: boolean;
  /** The effective value ("<redacted>" for writeOnly keys). */
  value?: unknown;
};

/** C1 value formats of string keys (and string[] items). */
export type SettingFormat = NonNullable<S['SettingShape']['format']>;

/** C1: the kinds of object a value may name. */
export type SettingRef = NonNullable<S['SettingShape']['ref']>;

/** C1: one allowed value of a closed set. */
export type SettingEnumOption = S['SettingOption'];

/** C1: the shape of a value (a list item, a map key or value). */
export type SettingShape = S['SettingShape'];

/** C1: one field of an object shape (with label, help, required, default). */
export type SettingShapeField = S['SettingField'];

/** C1 settings metadata of a key (GET /settings/_schema); every field is optional. */
export type SettingMeta = Pick<S['SettingKey'], 'enum' | 'min' | 'max' | 'presets' | 'format' | 'ref' | 'items' | 'keys' | 'values' | 'fields' | 'group' | 'label'>;

/** GET|PATCH /settings and /node/config: the keys of one scope under `settings`. */
export type SettingsBody = S['SettingsBody'];

/** GET /nodes row. `ready` is absent for peers until scatter-gather lands. */
export type NodeInfo = S['NodeInfo'];

/** One component of the /healthz document (internal/health Component). */
export interface HealthComponent {
  ready: boolean;
  message?: string;
  since?: string;
}

/** The /healthz document of a node. */
export interface HealthDoc {
  status?: string;
  components?: Record<string, HealthComponent>;
  unready?: string[] | null;
  version?: string;
  node?: string;
  [key: string]: unknown;
}

/** GET /nodes/{name}/health. */
export type NodeHealth = Omit<S['NodeHealth'], 'health'> & { health: HealthDoc };

/** GET /cluster: store driver, leader, epoch and shape. */
export type ClusterInfo = S['ClusterInfo'];

/** GET /cluster/enrollment: the local enrollment source, reviewed before activation or an invitation. */
export type ClusterEnrollmentInfo = S['ClusterEnrollmentInfo'];
export type ActivateClusterCommand = S['ActivateClusterCommand'];
export type ClusterActivationReceipt = S['ClusterActivationReceipt'];
export type ClusterJoinTokenCommand = S['ClusterJoinTokenCommand'];
/** Carries the invitation, a bearer secret: never cache, log or route it. */
export type ClusterJoinTokenReceipt = S['ClusterJoinTokenReceipt'];
/** GET /cluster/promotion. `installed` is sent back exactly as received
 * (its revision and term epoch are strings on the wire). */
export type ClusterPromotionInfo = S['ClusterPromotionInfo'];
export type ClusterPromoteCommand = S['ClusterPromoteCommand'];
export type ClusterPromotionReceipt = S['ClusterPromotionReceipt'];
/** GET /cluster/anchors: this node's managed root trust-anchor state (D369). */
export type RootAnchorStatus = S['RootAnchorStatus'];

/** GET /license: the effective license of the node (state, limits, licensed features). */
export type LicenseInfo = S['LicenseInfo'];

// ---------------------------------------------------------------------------
// Managed devices (dev-docs/device-agent.md 8). A list or a detail never
// carries a private DNS address, an enrollment token or its hash.

/** ClientGroup.spec.devices (api/v1alpha1 DeviceSettings): what the managed
 * devices of one group do. An absent field means its default (4.3). */
export interface GroupDevices {
  failMode?: 'open' | 'closed';
  portalBypass?: string;
  maxPause?: string;
  strict?: boolean;
  protected?: boolean;
  internalDomains?: string[];
  trustedNetworks?: DeviceTrustedNetwork[];
  updateChannel?: string;
  notice?: string;
  privateZones?: 'follow' | 'allow';
}

export interface DeviceTrustedNetwork {
  name: string;
  url: string;
  spki: string;
}

export type DeviceStatus = S['DeviceStatus'];
/** `status` is absent (or null) for a device that has never reported. */
export type DeviceInfo = Omit<S['DeviceInfo'], 'status'> & { status?: DeviceStatus | null };
export type DeviceList = Omit<S['DeviceList'], 'items'> & { items: DeviceInfo[] };
export type DeviceSeats = S['DeviceSeats'];
export type DeviceUpdate = S['DeviceUpdate'];
export type DeviceApproval = S['DeviceApproval'];
export type DeviceBatch = S['DeviceBatch'];
export type DeviceTokenInfo = S['DeviceTokenInfo'];
export type DeviceTokenRequest = S['DeviceTokenRequest'];
export type DeviceTokenCreated = S['DeviceTokenCreated'];
export type DeviceSetup = S['DeviceSetup'];
export type DeviceEndpointSetting = S['DeviceEndpointSetting'];
export type DeviceCheckResult = S['DeviceCheckResult'];
export type DeviceWarning = S['DeviceWarning'];
export type DeviceProfileRequest = S['DeviceProfileRequest'];
export type DeviceProfile = Omit<S['DeviceProfile'], 'device'> & { device: DeviceInfo };
export type DeviceActivation = S['DeviceActivation'];
export type DeviceState = DeviceInfo['state'];
export type DevicePlatform = DeviceInfo['platform'];

export interface DeviceQuery {
  state?: string;
  group?: string;
  q?: string;
  limit?: number;
  continue?: string;
}

/** GET /edge: the dnsdist and keepalived supervisors and the dnsdist backends. */
export type EdgeInfo = S['EdgeInfo'];
export type EdgeComponentState = S['EdgeComponent'];

/** GET /info/messages row. `object` is "Kind/namespace/name" or "Kind/name". */
export type DiagnosisMessage = S['DiagnosisMessage'];

export type VersionInfo = S['VersionOutputBody'];

/** GET /clients row: the top-clients ranking of the window. */
export type ClientItem = S['ClientItem'] & {
  /** Last query of the client (RFC 3339), when the server knows it. */
  last_seen?: string;
};

/** Client inventory plus the node/cluster scope that answered it. */
export interface ClientsResult extends ListEnvelope<ClientItem>, ScopeInfo {}

/** One audit event (internal/audit Event). */
export type AuditEvent = S['Event'];

/** GET /audit: a page of events with a keyset cursor. */
export type AuditPage = S['AuditPage'];

/** GET /audit/verify: integrity of the complete retained trail. */
export type AuditVerification = S['AuditVerification'];

export interface AuditQuery {
  kind?: string | undefined;
  name?: string | undefined;
  actor?: string | undefined;
  since?: string | undefined;
  limit?: number;
  /** The `continue` (or `cursor_next`) of the previous page. */
  cursor?: string | undefined;
  /** desc lists newest first; the server default is oldest first. */
  order?: 'asc' | 'desc';
}

/** One hit of GET /blocklists/_search?domain=; `list` is "namespace/name". */
export type ListSearchHit = Omit<S['ListSearchHit'], 'mode'> & { mode: 'block' | 'allow' };

/** DELETE /querylog. */
export type PurgeResult = S['PurgeResult'];

/** GET /doctor: the server-side half of `kudurru doctor` as this node sees it. */
export type DoctorCheck = S['DoctorCheck'];
export type DoctorReport = S['DoctorReport'];

// ---------------------------------------------------------------------------
// IAM reads. Hand-written from
// internal/auth/stack/iam.go and internal/auth/adminsock (see the header).

/** A local user (adminsock User). */
export type IamUser = S['IAMUser'];

/** A kudurru service account (stack ServiceAccountInfo). */
export interface IamServiceAccount {
  namespace: string;
  name: string;
  description?: string;
  disabled: boolean;
  builtinAdmin: boolean;
  /** Number of API tokens it holds. */
  tokens: number;
  /** The single writer (kudurru.io/managed-by); the reviewed commands change only api. */
  managedBy?: string;
}

/** An RBAC scope: cluster, or one zone ("zone" + name). */
export interface RbacScope {
  kind: 'cluster' | 'zone' | 'zonegroup' | 'clientgroup' | '';
  name?: string;
}

export interface RbacSubject {
  kind: 'User' | 'Group' | 'ServiceAccount';
  name: string;
  namespace?: string;
}

/** POST /iam/rolebindings: a public RoleBinding manifest without server metadata. */
export type RoleBindingDesired = S['RoleBindingDesired'];
/** The RoleBinding as stored, with its UID and resourceVersion. */
export type RoleBindingDocument = S['RoleBindingDocument'];

/** A role binding from the config file (source "config") or a RoleBinding object (stack RoleBindingInfo). */
export interface IamRoleBinding {
  source: 'config' | 'object';
  namespace?: string;
  name: string;
  role: string;
  scope: RbacScope;
  subjects: RbacSubject[] | null;
  managedBy?: string;
}

/** A configured OIDC provider, without secrets (stack IdentityProviderInfo). */
export interface IamIdentityProvider {
  id: string;
  displayName: string;
  issuer: string;
  clientID: string;
  cliClientID?: string;
  scopes?: string[] | null;
  redirectURL?: string;
  source?: 'config' | 'object';
}

// IAM writers on the complete SQLite runtime (D294, D396). Every replace and
// delete names the exact UID and resourceVersion of the reviewed read.
export type CreateLocalUserRequest = S['CreateLocalUserRequest'];
export type UpdateLocalUserRequest = S['UpdateLocalUserRequest'];
export type ResetLocalUserPasswordRequest = S['ResetLocalUserPasswordRequest'];
/** The exact UID and resourceVersion a reviewed replace or delete names. */
export type ObjectReview = S['ObjectReview'];
export type ServiceAccountDesired = S['ServiceAccountDesired'];
/** A ServiceAccount as stored, with its UID and resourceVersion. */
export type ServiceAccountDocument = S['ServiceAccountDocument'];
export type ReplaceServiceAccountCommand = S['ReplaceServiceAccountCommand'];
/** POST /iam/serviceaccounts/{namespace}/{name}/tokens; the answer is a CreatedToken. */
export type CreateServiceAccountTokenRequest = S['CreateServiceAccountTokenRequest'];
export type IdentityProviderDesired = S['IdentityProviderDesired'];
export type IdentityProviderSpec = S['IdentityProviderSpec'];
/** An IdentityProvider object as stored; its client secret is a reference, never a value. */
export type IdentityProviderDocument = S['IdentityProviderDocument'];
export type ReplaceIdentityProviderCommand = S['ReplaceIdentityProviderCommand'];
export type ReplaceRoleBindingCommand = S['ReplaceRoleBindingCommand'];
export type RoleBindingReview = S['RoleBindingReview'];

/** The IAM list envelope; diagnoses explain ignored bindings or providers. */
export interface IamList<T> extends ListEnvelope<T> {
  diagnoses?: string[];
}

// Blocked-services and safe-search catalogue (D60) --------------------------

/** One blockable service of GET /catalogue/services. */
export interface CatalogueService {
  id: string;
  name: string;
  /** The category ID (GET /catalogue/categories). */
  category: string;
  /** kudurru, or adguard for a service of the opt-in AdGuard import (GPL-3.0). */
  origin?: 'kudurru' | 'adguard';
  /** SPDX licence of the entry. */
  license?: string;
  /** Services this one also needs: block them too to stop it (Fortnite requires epicgames). */
  requires?: string[];
  /** Services of the same vendor or closely tied to it. */
  related?: string[];
  /** A caveat about blocking the service. */
  note?: string;
  /** The list name the query log records, "service:<id>". */
  list: string;
  rules: number;
  domains: string[];
  source: string;
  /** API path of the service's logo (/api/v1/catalogue/icons/{slug}.svg); absent: no logo, show a monogram. */
  icon?: string;
  /** The logo for dark backgrounds, when the default one is dark artwork. */
  iconOnDark?: string;
}

/** One safe-search engine of GET /catalogue/safesearch. */
export interface SafeSearchEngine {
  id: string;
  name: string;
  /** The list name the query log records, "safesearch:<id>". */
  list: string;
  target?: string;
  moderateTarget?: string;
  addresses?: string[];
  domains: number;
  source: string;
  /** API path of the engine's logo; absent when the binary has none. */
  icon?: string;
  iconOnDark?: string;
}

/** One category of GET /catalogue/categories. */
export type CatalogueCategory = S['CatalogueCategory'];

/** One active source of services (GET /catalogue sources). */
export type CatalogueSourceInfo = Omit<S['CatalogueSourceInfo'], 'refresh'> & { refresh?: CatalogueInfo['refresh'] };

/** GET /catalogue. */
export interface CatalogueInfo {
  schemaVersion: number;
  version: string;
  license: string;
  homepage?: string;
  origin: string;
  digest: string;
  services: number;
  categories?: number;
  safeSearchEngines: number;
  refresh?: { url: string; lastAttempt?: string; lastSuccess?: string; lastError?: string };
  /** The active sources of services and their licences (kudurru always, AdGuard when opted in). */
  sources?: CatalogueSourceInfo[];
}

/** GET /catalogue/icons (C4): the icons this binary embeds. */
export type CatalogueIconIndex = ListEnvelope<S['CatalogueIcon']>;

// Policy current state (ux-plan C3) ------------------------------------------

/**
 * GET /policies/{namespace}/{name}/state. Refs are "namespace/name";
 * shadowedBy ignores schedules; stats24h and groups[].seen24h are absent
 * without a query log.
 */
export type PolicyState = Omit<S['PolicyState'], 'took_ms' | 'conditions' | 'shadowedBy'> & {
  conditions: Condition[];
  shadowedBy?: string[] | null;
  took_ms?: number;
};

// Unblock requests (the block page's "ask to allow") ------------------------

/** One request from the block page (GET /unblockrequests/{namespace}/{name}). */
export type UnblockRequest = S['UnblockRequest'];
export type UnblockState = UnblockRequest['state'];
/** How the client was recorded under querylog.privacy. */
export type UnblockClientPrivacy = UnblockRequest['clientPrivacy'];
/** Why the name was blocked; list is "ns/name", "service:<id>" or "safesearch:<engine>". */
export type UnblockBlock = S['UnblockBlock'];
/** The allow entry an approval created. */
export type UnblockAllow = S['UnblockAllow'];
/** One earlier decision of a request asked again. */
export type UnblockDecision = S['UnblockDecision'];
export type UnblockCounts = S['UnblockCounts'];
/** GET /unblockrequests: newest first; counts cover every request. */
export type UnblockRequestList = S['UnblockRequestList'];
/** POST …/approve; an empty duration is permanent. */
export type UnblockApproval = S['UnblockApproval'];
export type UnblockScope = NonNullable<UnblockApproval['scope']>;
export type UnblockMatch = NonNullable<UnblockApproval['match']>;
/** POST …/deny. */
export type UnblockDenial = S['UnblockDenial'];
/** The answer of approve and deny; skipped policies are managed elsewhere. */
export type UnblockDecisionResult = S['UnblockDecisionResult'];

// Allowlist, Denylist and the per-source entries browser ---------------------
//
// The routes alias the generated schemas (api/openapi.json); the BlockList
// fields they work on (spec.sources[].entries and exclude, status
// excluded and staleExcludes) are hand-written above with the object.

export type DomainAction = S['DomainEntry']['action'];
/** exact "ads.example.com", wildcard "*.example.com" (the name and every subdomain), regex RE2 without slashes. */
export type DomainEntryType = S['DomainEntry']['type'];
export type DomainOrigin = S['DomainEntry']['origin'];

/** One structured entry of a source (spec.sources[].entries, the ui-* lists; api/v1alpha1 ListEntry). */
export interface ListSourceEntry {
  value: string;
  type?: DomainEntryType;
  /** Omitted = true. */
  enabled?: boolean;
  comment?: string;
  created?: string;
  /** Actor "kind:id", e.g. "User:operator", "system". */
  createdBy?: string;
  modified?: string;
  origin?: DomainOrigin;
  /** UnblockRequest "ns/name" when origin is unblock. */
  request?: string;
}

/** One entry of GET /blocklists/{ns}/{name}/sources/{source}/entries (inline: the line; url/configMap: the normalised rule; entries: the rendered rule). */
export type ListEntry = S['SourceEntry'];

export type SourceEntriesKind = S['SourceEntries']['kind'];

/** GET …/sources/{source}/entries (503 unavailable while this node has no cached body). */
export type SourceEntriesPage = Omit<S['SourceEntries'], 'took_ms'> & { took_ms?: number };

export interface SourceEntriesQuery {
  q?: string;
  enabled?: 'true' | 'false';
  limit?: number;
  continue?: string;
}

/** Body of PATCH …/sources/{source}/entries: add/remove for inline sources, enable/disable for every kind. */
export type ListEntriesPatch = { [K in keyof S['SourceEntriesPatch']]?: string[] };

/** Answer of PATCH …/entries; servers before the allowlist stream answered processed{success,errors}. */
export type ListEntriesPatchResult = Partial<S['SourceEntriesResult']> & { processed?: Processed['processed'] };

/** Where one copy of a logical entry lives. */
export type DomainEntryList = S['DomainEntryList'];

/** One logical allow or deny entry (namespace, action, type, value) across its lists. */
export type DomainEntry = S['DomainEntry'];
export type DomainRegexImpact = S['DomainRegexImpact'];

/** One list behind the entries of GET /allowlist, /denylist or /domains. */
export type DomainListInfo = S['DomainListInfo'];

/** A policy that should reference a list but is managed elsewhere. */
export type DomainUnattached = S['DomainUnattached'];

export type DomainEntriesPage = Omit<S['DomainEntries'], 'took_ms'> & { took_ms?: number };

export interface DomainEntriesQuery {
  namespace?: string;
  /** /domains only. */
  action?: DomainAction;
  type?: DomainEntryType;
  enabled?: 'true' | 'false';
  /** Only entries, or only list exceptions (entries switched off in one list). */
  kind?: 'entry' | 'exception';
  /** "everyone", a group "ns/name", or "list:ns/name" for the exceptions of one list. */
  scope?: string;
  /** Substring of the value or comment (and of the list name for exceptions). */
  q?: string;
  limit?: number;
  continue?: string;
}

/** POST /allowlist|/denylist: 1..1000 values of one type; no groups = everyone. */
export type DomainEntriesCreate = Omit<S['DomainEntriesCreate'], 'values' | 'groups'> & { values: string[]; groups?: string[] };

export type DomainEntryPatch = Omit<S['DomainEntryPatch'], 'groups'> & { groups?: string[] };

export type DomainBatch = Omit<S['DomainEntriesBatch'], 'ids'> & { ids: string[] };

/** The answer of every write; skipped: policies that should reference a list but are managed elsewhere. */
export type DomainWriteResult = Omit<S['DomainWriteResult'], 'took_ms'> & { took_ms?: number };
export type MigrationRequest = S['MigrationRequest'];
export type MigrationPlan = Omit<S['Plan'], 'objects'> & { objects: AnyObject[] };
export type MigrationResult = S['MigrationResult'];
export type MigrationRun = S['MigrationRun'];
export type MigrationCutoverPlan = S['MigrationCutoverPlan'];
export type MigrationAuthorityChange = S['MigrationAuthorityChange'];

/** Public Enterprise presentation; no license or account details. */
export type BrandingInfo = S['BrandingInfo'];

export type ExternalUser = S['ExternalUser'];
export type ExternalUserCommand = S['ExternalUserCommand'];
export type ExternalUserPage = S['AuthListExternalUser'];

// ---------------------------------------------------------------------------
// Integrations (docs/deploy/integrations.md, D367, D400)

/** GET /integrations/manifests: the provider types this node runs and its limits. */
export type IntegrationManifests = S['IntegrationManifests'];
export type IntegrationManifest = S['IntegrationManifest'];
export type IntegrationCredentialKey = S['IntegrationCredentialKey'];
/** One spec field this node's host refuses (effect refused) or accepts without effect (inert), D384. */
export type IntegrationFieldLimit = S['IntegrationFieldLimit'];
/** GET /integrations and /integrations/{ns}/{name}: status of one exact revision. */
export type IntegrationSummary = S['IntegrationSummary'];
/** The exact review a check, preview, sync, action or release is bound to. */
export type IntegrationReview = S['IntegrationReview'];
export type IntegrationExecutionResult = S['IntegrationExecutionResult'];
export type IntegrationPreview = S['IntegrationPreview'];
export type IntegrationPlanOperation = S['IntegrationPlanOperation'];
export type IntegrationPlanConflict = S['IntegrationPlanConflict'];
export type IntegrationRecord = S['IntegrationRecord'];
export type IntegrationAction = S['IntegrationAction'];
export type IntegrationReleaseResult = S['IntegrationReleaseResult'];

// ---------------------------------------------------------------------------
// Client inventory (GET /inventory, D397): devices from inventory integrations
// and this node's DHCP leases, whether or not they sent a query.

export type InventoryBody = S['InventoryBody'];
export type InventoryDevice = S['InventoryDevice'];
export type InventoryAddress = S['InventoryAddress'];
export type InventoryAddressState = InventoryAddress['state'];
/** GET /inventory filters; empty values are not sent. */
export interface InventoryQuery {
  source?: string;
  kind?: '' | 'inventory' | 'dhcp';
  stale?: '' | 'true' | 'false';
  q?: string;
  limit?: number;
  continue?: string;
}

/** api/v1alpha1 CredentialReference: a reference to a credential, never its value. */
export interface CredentialReference {
  file?: string;
  env?: string;
  /** Accepted by the CRD; not resolved for Integrations by either host. */
  secretRef?: { name: string; key: string };
}

/** api/v1alpha1 IntegrationSpec; the provider block sits under the manifest's configField. */
export interface IntegrationSpec {
  type: string;
  credentials?: Record<string, CredentialReference>;
  resync?: string;
  suspend?: boolean;
  deletionPolicy?: 'Retain' | 'Delete';
  [configField: string]: unknown;
}

export interface IntegrationStatus {
  observedGeneration?: number;
  conditions?: Condition[];
  lastSyncTime?: string;
  records?: { managed?: number; drift?: number; conflicts?: number };
  clients?: number;
}

/** An Integration object of /objects/integrations (metadata may carry a deletion timestamp). */
export type Integration = Omit<KObject<'Integration', IntegrationSpec, IntegrationStatus>, 'metadata'> & {
  metadata: ObjectMeta & { deletionTimestamp?: string; finalizers?: string[] };
};
