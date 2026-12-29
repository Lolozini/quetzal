// Typed client for the Quetzal API. Cookies carry the session, so every
// request uses credentials: "include".
import type { Note } from "./notes";
import { forgetConsoleHistory } from "./consoleHistory";
import { ERROR_TEXTS, type ErrorParams } from "./errors";
import type { TFunc } from "./i18n";

export interface User {
  id: number;
  username: string;
  email?: string;
  // Whether the address's owner opened a link mailed to it.
  emailVerified?: boolean;
  // Language of the mails sent to the account; absent until the panel saved one.
  lang?: string;
  // An address waiting for confirmation; email stays the account's until then.
  pendingEmail?: string;
  isAdmin: boolean;
  adminRoleId?: number | null;
  adminPerms?: string[];
  maxServers?: number;
  maxMemoryMB?: number;
  maxCpuMilli?: number;
  maxStorageMB?: number;
  twoFactorEnabled?: boolean;
  // Set when the panel requires a second factor and this account has none: the
  // session reaches only enrolment until it does.
  twoFactorRequired?: boolean;
  createdAt?: string;
  // How many servers the account owns (in the admin's user list).
  servers?: number;
}

export interface AdminRole {
  id: number;
  name: string;
  description: string;
  permissions: string[];
  createdAt?: string;
  updatedAt?: string;
}

export interface AdminPermInfo {
  key: string;
  description: string;
}

// hasAdminPerm mirrors the server: superadmins hold every admin permission;
// scoped admins hold the resolved set in adminPerms.
export function hasAdminPerm(user: User, perm: string): boolean {
  return user.isAdmin || !!user.adminPerms?.includes(perm);
}

// isAnyAdmin reports whether the user has any administrative access (so the
// Admin section should be shown).
export function isAnyAdmin(user: User): boolean {
  return user.isAdmin || (user.adminPerms?.length ?? 0) > 0;
}

export interface EmailSettings {
  configured: boolean;
  host: string;
  port: string;
  username: string;
  from: string;
  replyTo?: string;
  tls: string;
  hasPassword: boolean;
  publicUrl: string;
}

export interface EmailSettingsInput {
  host: string;
  port: string;
  username: string;
  password: string;
  from: string;
  replyTo?: string;
  tls: string;
  publicUrl: string;
}

export interface NetworkSettings {
  // endpointHost is the DNS name published to players instead of the node IP.
  endpointHost: string;
  // nodeAddress is the detected node IP, shown as a hint for the DNS record.
  nodeAddress: string;
}

// OrphanNamespaces is what the controller found on one cluster: namespaces whose
// server is not in the database. It deletes them, volume included, after
// graceSeconds, or leaves them alone when there are too many at once (refused).
// A restored database backup looks exactly like this.
export interface OrphanNamespaces {
  clusterId: number;
  cluster: string;
  since: string;
  names: string[];
  managed: number;
  refused: boolean;
  graceSeconds: number;
}

// TransferCopy is what a finished transfer left on the cluster a server came
// from. The controller deletes it as soon as it can; late says it is taking long.
export interface TransferCopy {
  server: string;
  namespace: string;
  clusterId: number;
  cluster: string;
  since: string;
  late: boolean;
  reason?: string;
}

// LoginResult is either the authenticated user or a 2FA challenge: when the
// account has two-factor enabled, the password step returns twoFactorRequired
// and the client must resubmit with a code. A challenge has no user ID; a
// logged-in user's twoFactorRequired flag instead means enrolment is required.
export type LoginResult = User | { twoFactorRequired: true };

export interface ServerAccess {
  id: number;
  serverId: number;
  userId: number;
  username?: string;
  permissions: string[];
}

// ServerInvite is an invitation waiting in someone's mailbox. Its token is only
// ever in the mail.
export interface ServerInvite {
  id: number;
  serverId: number;
  email: string;
  permissions: string[];
  invitedBy: number;
  invitedByName?: string;
  createdAt: string;
  expiresAt: string;
}

// FileUpload is a file being sent to a server in pieces (see upload.ts).
export interface FileUpload {
  id: string;
  serverId: number;
  path: string;
  kind: "file" | "archive";
  format?: string;
  size: number;
  // received is how much has arrived; -1 in a list, where it is not looked up.
  received: number;
  chunkMax: number;
  createdAt: string;
  expiresAt: string;
}

// InviteInfo is what an invitation link offers, read before signing in.
export interface InviteInfo {
  server: string;
  invitedBy: string;
  email: string;
  permissions: string[];
  expiresAt: string;
  signup: boolean;
}

export const ALL_PERMISSIONS = [
  "view",
  "power",
  "console",
  "schedules",
  "backups",
  "files",
  "settings",
  "databases",
  "delete",
] as const;

export interface DatabaseHost {
  id: number;
  name: string;
  kind: "external" | "managed";
  host: string;
  port: number;
  connectHost: string;
  connectPort: number;
  adminUser: string;
  maxDatabases: number;
  tlsMode?: "" | "verify" | "skip-verify" | "disabled";
  tlsCA?: string;
  namespace?: string;
  image?: string;
  storageSize?: string;
  reachable: boolean;
  statusMessage?: string;
  lastCheckedAt?: string;
  databases?: number;
  // Set when a superadmin last saved the host's addresses: only then do
  // servers reach it at a private or in-cluster address.
  addressTrusted?: boolean;
}

export interface ServerDatabase {
  id: number;
  serverId: number;
  hostId: number;
  databaseName: string;
  username: string;
  remote: string;
  host?: string;
  port?: number;
  hostName?: string;
  password?: string; // only present on create/get/rotate
  // After a rotation: connections opened with the old password are still there.
  connectionsKept?: boolean;
  createdAt: string;
  // The database's latest import of an SQL file (listed databases only).
  lastImport?: DatabaseImport;
}

// DatabaseImport is the load of an SQL file of the server's into a database,
// run on a stopped server that cannot start until it is done.
export interface DatabaseImport {
  id: number;
  phase: BackupPhase;
  path: string;
  wipe: boolean;
  message?: string;
  notes?: Note[]; // the message as codes (notes.ts)
  createdAt: string;
  completedAt?: string;
}

export interface FileEntry {
  name: string;
  size: number;
  // Last modification, Unix seconds (absent when the image cannot tell).
  mtime?: number;
  dir: boolean;
}

export interface SSHKey {
  id: number;
  createdAt: string;
  userId: number;
  name: string;
  publicKey: string;
  fingerprint: string;
}

export interface SFTPInfo {
  enabled: boolean;
  username: string;
  port: number;
  // host is the DNS name / node address to connect to (empty until provisioned).
  host: string;
}

export interface AuditEntry {
  id: number;
  createdAt: string;
  userId: number;
  username: string;
  serverId?: number;
  serverName?: string;
  action: string;
  detail?: string;
  notes?: Note[]; // the detail as codes (notes.ts)
}

export interface APIKey {
  id: number;
  userId: number;
  name: string;
  prefix: string;
  createdAt: string;
  lastUsedAt?: string;
}

export interface TemplateVariable {
  name: string;
  description?: string;
  envVariable: string;
  type: string;
  default?: string;
  // The template has a default this account is not shown: left blank, it applies.
  hasDefault?: boolean;
  viewable?: boolean;
  required?: boolean;
  options?: string[];
  editable: boolean;
  secret?: boolean;
}

export interface TemplateImage {
  displayName: string;
  ref: string;
  default?: boolean;
}

export interface Template {
  id: number;
  slug: string;
  name: string;
  author?: string;
  category?: string;
  description?: string;
  version?: number;
  images: TemplateImage[];
  variables: TemplateVariable[];
  // The command the game starts with, {{VARIABLES}} included; empty when the
  // image's entrypoint starts it.
  startup?: string;
  ports?: { name: string; port: number; protocol: string }[];
  // Ports inferred from port-like variables when the template declares none
  // (imported eggs), each on TCP and UDP; used to pre-fill the create form's
  // ports editor. One is primary only when the game's port is a variable.
  suggestedPorts?: { name: string; port: number; protocol: string; primary?: boolean }[];
  // The egg hands the game its allocation (SERVER_PORT): the game listens on
  // the primary port it is given, which the create form asks for.
  allocatedPort?: boolean;
  // The script is given to those who manage templates; hasInstall to everyone.
  install?: { image?: string; entrypoint?: string; script?: string };
  hasInstall?: boolean;
  features?: string[];
  // How a sleeping server tells a player from a scanner: "minecraft", "any",
  // or unset (Minecraft for templates with the "eula" feature).
  wakeProtocol?: string;
  // What a clean reinstall keeps by default on this template's servers, as
  // set by an administrator; effectiveReinstallKeep is it with the game's
  // default applied (the Minecraft Java world and player lists for templates
  // with the "eula" feature), computed by the panel.
  reinstallKeep?: string[];
  effectiveReinstallKeep?: string[];
}

// wakesOnMinecraftLogin mirrors Template.EffectiveWakeProtocol on the server.
export function wakesOnMinecraftLogin(t: Template): boolean {
  return t.wakeProtocol ? t.wakeProtocol === "minecraft" : !!t.features?.includes("eula");
}

export interface ServerStatus {
  phase: string;
  endpoints?: string[];
  address?: string;
  // Which of the server's ports each address reaches: 9987/UDP at
  // lolozini.fr:30025.
  portEndpoints?: PortEndpoint[];
  message?: string;
  notes?: Note[]; // the message as codes (notes.ts)
  // The last error line of a crashed run's log, for readers who hold the
  // console only.
  crashLog?: string;
}

export interface PortEndpoint {
  port: number;
  protocol: string;
  address: string;
  primary?: boolean;
}

// endpointLines groups a server's addresses by the port they reach, one line
// for a port served on TCP and UDP at the same address.
export function endpointLines(st: ServerStatus): { port: number; protocols: string[]; address: string; primary: boolean }[] {
  const out: { port: number; protocols: string[]; address: string; primary: boolean }[] = [];
  for (const pe of st.portEndpoints ?? []) {
    const same = out.find((o) => o.port === pe.port && o.address === pe.address);
    if (same) {
      if (!same.protocols.includes(pe.protocol)) same.protocols.push(pe.protocol);
      same.primary = same.primary || !!pe.primary;
      continue;
    }
    out.push({ port: pe.port, protocols: [pe.protocol], address: pe.address, primary: !!pe.primary });
  }
  return out;
}

export type ExposeType = "ClusterIP" | "NodePort" | "LoadBalancer";

export interface Expose {
  type?: ExposeType;
  annotations?: Record<string, string>;
  preserveClientIP?: boolean;
  // Where players are sent when a router or a DNS name stands between them and
  // the cluster; shown in place of the address worked out. Administrators only.
  public?: PublicAddress;
}

export interface PublicAddress {
  host?: string;
  // Public port per server port, keyed "<port>/<TCP|UDP>".
  ports?: Record<string, number>;
}

export interface Hibernation {
  enabled: boolean;
  idleMinutes: number;
  wakeOnConnect?: boolean;
  proxy?: boolean;
  /** Connections and UDP flows the proxy takes from one source address; 0 or absent is its default. */
  maxPerAddress?: number;
  wakesPerAddress?: number;
  /** With proxy: start each TCP connection to the game with a PROXY protocol v2 header carrying the player's address. */
  proxyProtocol?: boolean;
}

/** What the transparent proxy holds in all, and so the most worth setting per address. */
export const PROXY_MAX_PER_ADDRESS = 256;

/** The highest limit of wakes an hour for one address. */
export const MAX_WAKES_PER_ADDRESS = 60;

export interface Port {
  name: string;
  port: number;
  protocol: string;
  primary?: boolean;
  nodePort?: number;
}

export interface Server {
  id: number;
  slug: string;
  displayName: string;
  namespace: string;
  desiredState: string;
  ownerId?: number;
  // What the signed-in user may do on this server: every permission for its
  // owner and the servers' administrators, a subuser's grant otherwise.
  myPermissions?: string[];
  templateId?: number;
  image: string;
  // The server's own startup command, set by an administrator; absent when it
  // runs its template's.
  startup?: string;
  // What the server's last clean reinstall kept, offered again for its next.
  reinstallKeep?: string[];
  env?: Record<string, string>;
  resources: { memory?: string; cpu?: string };
  storage: { type: string; size?: string; storageClass?: string };
  ports?: Port[];
  expose: Expose;
  hibernation?: Hibernation;
  hibernated?: boolean;
  sftp?: { enabled: boolean };
  // Slugs of the servers this one may reach inside the cluster.
  reaches?: string[];
  eulaAccepted?: boolean;
  clusterId?: number;
  transfer?: TransferState;
  status: ServerStatus;
}

export interface TransferState {
  phase: "BackingUp" | "Restoring" | "Committing";
  sourceCluster: number;
  targetCluster: number;
  prevState: string;
  message?: string;
  notes?: Note[]; // the message as codes (notes.ts)
  startedAt?: string;
  // Set once a cancel has been asked for; the controller undoes the move on its
  // next tick, so the flag outlives the request by a few seconds.
  cancelled?: boolean;
}

// InstallLog is the output of a server's setup steps. A template with no install
// script or no config.files simply has no such container, which shows up as a
// per-step error rather than one opaque failure.
export interface InstallLog {
  pod: string;
  steps: {
    step: string;
    log?: string;
    // What Kubernetes says about the step. This is the whole answer when there
    // is no log: a step that never started wrote nothing, and showing only its
    // empty output reads as "there was no install".
    state?: string;
    message?: string;
    error?: string;
  }[];
  // The last install, kept when its pod goes: alone when there is no pod, and
  // absent when the steps already show it.
  last?: { endedAt: string; state: string; message?: string; log: string };
}

export interface ServerStats {
  // false when there is nothing to measure (no pod, no metrics on the cluster):
  // reason says why, and usage is absent.
  available?: boolean;
  reason?: string;
  cpuMillicores?: number;
  memoryBytes?: number;
  cpuLimit?: string;
  memoryLimit?: string;
  // Cumulative network counters (client derives a rate) + disk usage. Present
  // only when the pod exposes them (a shell + df in the image).
  rxBytes?: number;
  txBytes?: number;
  diskTotalBytes?: number;
  diskUsedBytes?: number;
}

export type ScheduleAction = "start" | "stop" | "restart" | "command" | "backup";

export interface ScheduleTask {
  action: ScheduleAction;
  payload?: string;
  timeOffset: number; // seconds to wait before this task
  continueOnFailure?: boolean;
}

export interface Schedule {
  id: number;
  serverId: number;
  name: string;
  cron: string;
  tasks?: ScheduleTask[];
  action?: ScheduleAction; // legacy mirror of the first task
  payload?: string;
  enabled: boolean;
  // IANA zone the cron is read in; absent means the control plane's own, which
  // in a container is UTC.
  timezone?: string;
  // Backups of this schedule to keep, apart from the server's others; absent
  // when they follow the panel's retention.
  keepLast?: number;
  nextRun?: string;
  lastRun?: string;
  lastStatus?: string;
  lastNotes?: Note[];
}

export interface ScheduleInput {
  name: string;
  cron: string;
  tasks: ScheduleTask[];
  enabled: boolean;
  timezone?: string;
  keepLast?: number;
}

// browserTimeZone is the reader's own IANA zone, used to prefill a new
// schedule's zone: "4am" then means 4am where they are, without anyone having
// to know the control plane runs in UTC.
export function browserTimeZone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || "";
  } catch {
    return "";
  }
}

export interface BackupConfig {
  endpoint: string;
  bucket: string;
  prefix: string;
  region: string;
  useSSL: boolean;
  keepLast: number;
  runnerImage: string;
  configured: boolean;
  hasCredentials: boolean;
  hasPassword: boolean;
  // Whether the caller sees the target and may change keepLast (settings
  // admins). Others only learn whether backups are configured.
  editable: boolean;
  // Whether the caller may change the target itself (superadmins).
  targetEditable: boolean;
}

export interface BackupConfigInput {
  endpoint: string;
  bucket: string;
  prefix?: string;
  region?: string;
  useSSL: boolean;
  keepLast: number;
  runnerImage?: string;
  accessKey?: string;
  secretKey?: string;
  repoPassword?: string;
}

export type BackupDirection = "backup" | "restore";
// "Deleting" means the record is on its way out while its restic snapshot is
// being removed from the repository; it disappears once that succeeds.
export type BackupPhase = "Pending" | "Running" | "Succeeded" | "Failed" | "Deleting";

export interface Backup {
  id: number;
  serverId: number;
  direction: BackupDirection;
  phase: BackupPhase;
  sourceId?: number;
  sizeBytes?: number;
  message?: string;
  notes?: Note[]; // the message as codes (notes.ts)
  createdAt: string;
  completedAt?: string;
  // Made to a backup target the panel no longer uses: it can't be restored.
  otherTarget?: boolean;
  // A backup: the server's databases dumped into it with the files. A
  // restore: those it loads back.
  databases?: string[];
  // A restore asked to load the backup's databases back too.
  withDatabases?: boolean;
  // A backup: the server's .quetzalignore as it read then, the paths it left
  // out. A restore of it leaves them as they are on the server.
  ignored?: string;
  // A backup of every file whatever .quetzalignore says (a transfer's).
  full?: boolean;
}

export interface ClusterSetup {
  manifest: string;
  kubeconfigScript: string;
  namespace: string;
  serviceAccount: string;
}

export interface Cluster {
  id: number;
  slug: string;
  name: string;
  inCluster: boolean;
  defaultStorageClass?: string;
  // endpointHost overrides the panel-wide hostname for servers on this cluster.
  endpointHost?: string;
  reachable: boolean;
  version?: string;
  nodeCount?: number;
  lastCheckedAt?: string;
  statusMessage?: string;
  networkPolicies?: "enforced" | "ignored";
}

export interface StorageClassInfo {
  name: string;
  provisioner: string;
  isDefault: boolean;
}

export interface ClusterNode {
  name: string;
  ready: boolean;
  version: string;
  os: string;
  cpu: string;
  memory: string;
  internalIP?: string;
}

export type ChannelType = "discord" | "webhook" | "email";

export interface ReinstallRequest {
  wipeData: boolean;
  // With wipeData: the paths the wipe spares (a clean reinstall), relative to
  // the server's files, shell patterns allowed.
  keep?: string[];
  template?: string;
  image?: string;
  env?: Record<string, string>;
}

export interface ReinstallResult {
  status: "reinstalling" | "switched";
  wipeData: boolean;
  // What the wipe spares, as the panel stored it.
  keep: string[];
  template: string;
  image: string;
  reset: string[];
  // The server had a startup command of its own; it runs the new template's.
  startupDropped?: boolean;
}

export interface NotificationChannel {
  id: number;
  createdAt: string;
  updatedAt: string;
  name: string;
  type: ChannelType;
  enabled: boolean;
  serverId: number;
  events: string[];
  // config holds the non-secret settings (e.g. email host/port/from/to/tls).
  config: Record<string, string>;
  // secrets reports which secret keys are configured, without their values.
  secrets: Record<string, boolean>;
  // Delivery health: events missed in a row since the last success, and why.
  failureStreak: number;
  lastError?: string;
  lastErrorAt?: string;
  lastDeliveryAt?: string;
}

export interface ChannelInput {
  name: string;
  type: ChannelType;
  enabled: boolean;
  serverId: number;
  events: string[];
  config: Record<string, string>;
}

export interface EventEntry {
  id: number;
  createdAt: string;
  type: string;
  serverId?: number;
  userId?: number;
  username?: string;
  message: string;
  notes?: Note[]; // the message as codes (notes.ts)
  data?: Record<string, string>;
}

// Event types offered as filter checkboxes; an empty selection means "all".
export const EVENT_TYPES = [
  "server.running",
  "server.stopped",
  "server.crashed",
  "server.install-failed",
  "server.oomkilled",
  "server.restarted",
  "server.hibernated",
  "server.power",
  "server.create",
  "server.delete",
  "backup.create",
  "backup.restore",
  "backup.succeeded",
  "backup.failed",
  "restore.succeeded",
  "restore.failed",
  "database.imported",
  "database.import-failed",
  "schedule.create",
  "schedule.run",
  "server.transfer",
  "server.port-moved",
  "namespace.orphaned",
  "sftp.write",
  "sftp.delete",
] as const;

export type PowerAction = "start" | "stop" | "restart" | "kill";

// Phases in which a server has no pod: nothing to sample, stream or attach to.
// Shared so the console and the stats panel can't drift apart. "" covers a
// server whose status hasn't loaded yet.
export const OFFLINE_PHASES = ["", "Stopped", "Suspended", "Hibernated"];

async function req<T>(method: string, path: string, body?: unknown): Promise<T> {
  const res = await fetch(path, {
    method,
    credentials: "include",
    headers: body ? { "Content-Type": "application/json" } : undefined,
    body: body ? JSON.stringify(body) : undefined,
  });
  if (!res.ok) throw await refused(res);
  // Any success may legitimately carry no body — 204 on a delete, 202 when the
  // work was only accepted — so parse only what is actually there. Calling
  // res.json() on an empty body throws, which would surface a completed action
  // as a failure.
  if (res.status === 204 || res.status === 205) return undefined as T;
  const text = await res.text();
  if (!text) return undefined as T;
  return JSON.parse(text) as T;
}

// PolicyImpact is what a two-factor policy would hold back: the accounts it
// covers that have no second factor, and the API keys they hold.
export interface PolicyImpact {
  accounts: number;
  apiKeys: number;
}

export interface SecuritySettings {
  requireTwoFactor: string;
  options: string[];
  // What each policy would hold back, by policy.
  impact?: Record<string, PolicyImpact>;
  inviteSignup: boolean;
}

// What an egg import does when its template's slug is taken.
export type ImportIfExists = "replace" | "copy";

interface ErrorBody {
  error?: string;
  code?: string;
  params?: ErrorParams;
}

export class ApiError extends Error {
  // code is the API's stable name for the error, "" when a proxy answered;
  // params are the values its message holds.
  readonly code: string;
  readonly params: ErrorParams;
  // data is the error's JSON body, for the errors that say more than a message
  // (an egg import's 409 describes the template in the way).
  constructor(public status: number, message: string, public data?: unknown) {
    super(message);
    const body = data as ErrorBody | null | undefined;
    this.code = body?.code ?? "";
    this.params = body?.params ?? {};
  }
}

// refused turns a refused request into the ApiError to throw.
async function refused(res: Response): Promise<ApiError> {
  let data: unknown;
  try {
    data = await res.json();
  } catch {
    /* not JSON: a proxy in front of the panel answered */
  }
  const err = new ApiError(res.status, (data as ErrorBody | undefined)?.error || res.statusText, data);
  // Session expired/invalid: let the app return to the login screen. A current
  // password typed wrong is a 401 too, from a session that is fine.
  if (res.status === 401 && err.code !== "current_password_incorrect") {
    forgetConsoleHistory();
    window.dispatchEvent(new Event("quetzal:unauthorized"));
  }
  return err;
}

// errorMessage says an error in the active language. The API's stable code picks
// the words; an error without words of its own (a generic code, or no JSON at
// all) keeps the server's message, translated if it is a known one: a file
// operation's refusal comes from the helper in the server's pod, as text.
export function errorMessage(error: unknown, t: TFunc): string {
  const text = error instanceof ApiError ? ERROR_TEXTS.get(error.code) : undefined;
  if (text && error instanceof ApiError) return text(t, error.params);
  const message = error instanceof Error ? error.message : String(error);
  const translated = t(message);
  if (translated !== message) return translated;
  const colon = message.indexOf(": ");
  if (colon > 0) {
    const prefix = message.slice(0, colon);
    const translatedPrefix = t(prefix);
    if (translatedPrefix !== prefix) return t("{text}: {detail}", { text: translatedPrefix, detail: message.slice(colon + 2) });
  }
  return message;
}

// ImportConflict is the body of an egg import refused because its slug is taken.
export interface ImportConflict {
  existing: { slug: string; name: string; version: number; servers: number };
}

// rawTemplate sends a raw JSON string body (the egg / native template), not a
// JSON.stringify of an object, since the server reads the body verbatim.
async function rawTemplate(method: string, path: string, body: string): Promise<Template> {
  const res = await fetch(path, {
    method,
    credentials: "include",
    headers: { "Content-Type": "application/json" },
    body,
  });
  if (!res.ok) throw await refused(res);
  return (await res.json()) as Template;
}

export interface VersionInfo {
  version: string;
  commit: string;
  date: string;
  go: string;
}

export const api = {
  setupStatus: () => req<{ needed: boolean; codeRequired?: boolean }>("GET", "/api/setup/status"),
  setup: (username: string, password: string, email?: string, setupCode?: string) =>
    req<User>("POST", "/api/setup", { username, password, email, setupCode }),
  login: (username: string, password: string, code?: string) =>
    req<LoginResult>("POST", "/api/login", { username, password, code }),
  logout: () => {
    forgetConsoleHistory();
    return req<void>("POST", "/api/logout");
  },
  me: () => req<User>("GET", "/api/me"),
  version: () => req<VersionInfo>("GET", "/api/version"),

  // Self-service password reset.
  forgotPassword: (identifier: string) =>
    req<{ ok: boolean }>("POST", "/api/forgot-password", { identifier }),
  resetPassword: (token: string, password: string) =>
    req<void>("POST", "/api/reset-password", { token, password }),
  // The password (and the two-factor code, if the account has one) prove who asks:
  // the address decides who can reset the password. Keeping the address needs neither.
  setMyEmail: (email: string, password = "", code = "") => req<User>("PUT", "/api/me/email", { email, password, code }),
  // The language of the mails sent to the account.
  setMyLang: (lang: string) => req<void>("PUT", "/api/me/lang", { lang }),
  resendEmailConfirmation: () => req<User>("POST", "/api/me/email/confirmation"),
  cancelPendingEmail: () => req<User>("DELETE", "/api/me/email/pending"),
  confirmEmail: (token: string) => req<{ email: string }>("POST", "/api/confirm-email", { token }),
  // System email settings (admin).
  emailSettings: () => req<EmailSettings>("GET", "/api/email-settings"),
  setEmailSettings: (body: EmailSettingsInput) =>
    req<void>("PUT", "/api/email-settings", body),
  testEmail: (to?: string) => req<void>("POST", "/api/email-settings/test", { to }),
  // Network settings (admin): the DNS name published in external endpoints.
  networkSettings: () => req<NetworkSettings>("GET", "/api/network-settings"),
  transferCopies: () => req<TransferCopy[]>("GET", "/api/transfer-copies"),
  orphanNamespaces: () => req<OrphanNamespaces[]>("GET", "/api/orphan-namespaces"),
  setNetworkSettings: (endpointHost: string) =>
    req<void>("PUT", "/api/network-settings", { endpointHost }),

  templates: () => req<Template[]>("GET", "/api/templates"),
  template: (slug: string) => req<Template>("GET", `/api/templates/${encodeURIComponent(slug)}`),
  // Egg/template management (admin). Import/update send raw JSON bodies. An
  // import whose slug is taken is refused (409) unless ifExists says to replace
  // that template or to add a copy beside it.
  importEgg: async (eggJson: string, ifExists?: ImportIfExists): Promise<Template> =>
    rawTemplate("POST", `/api/templates/import${ifExists ? `?ifExists=${ifExists}` : ""}`, eggJson),
  updateTemplate: async (slug: string, templateJson: string): Promise<Template> =>
    rawTemplate("PUT", `/api/templates/${encodeURIComponent(slug)}`, templateJson),
  deleteTemplate: (slug: string) =>
    req<void>("DELETE", `/api/templates/${encodeURIComponent(slug)}`),
  templateExportUrl: (slug: string) => `/api/templates/${encodeURIComponent(slug)}/export`,
  importEggUrl: (url: string, ifExists?: ImportIfExists) =>
    req<Template>("POST", `/api/templates/import-url${ifExists ? `?ifExists=${ifExists}` : ""}`, { url }),
  // q narrows by slug or display name, filtered in the database rather than
  // after shipping every server to the browser.
  servers: (q?: string) =>
    req<Server[]>("GET", `/api/servers${q ? `?q=${encodeURIComponent(q)}` : ""}`),
  server: (id: number) => req<Server>("GET", `/api/servers/${id}`),
  createServer: (body: CreateServerRequest) =>
    req<Server>("POST", "/api/servers", body),
  deleteServer: (id: number) => req<void>("DELETE", `/api/servers/${id}`),
  power: (id: number, action: PowerAction) =>
    req<{ action: string; result: string }>("POST", `/api/servers/${id}/power`, {
      action,
    }),
  // nodePorts moves ports, by number, to node ports of the panel's range (administrators).
  setExpose: (id: number, expose: Expose, nodePorts?: Record<string, number>) =>
    req<Server>("PATCH", `/api/servers/${id}`, { expose, nodePorts }),
  setHibernation: (id: number, hibernation: Hibernation) =>
    req<Server>("PATCH", `/api/servers/${id}`, { hibernation }),
  setServerEnv: (id: number, env: Record<string, string>) =>
    req<Server>("PATCH", `/api/servers/${id}`, { env }),
  renameServer: (id: number, name: string) => req<Server>("PATCH", `/api/servers/${id}`, { name }),
  setServerImage: (id: number, image: string) => req<Server>("PATCH", `/api/servers/${id}`, { image }),
  // An empty startup takes the server back to its template's (administrators).
  setServerStartup: (id: number, startup: string) => req<Server>("PATCH", `/api/servers/${id}`, { startup }),
  setServerReaches: (id: number, reaches: string[]) => req<Server>("PATCH", `/api/servers/${id}`, { reaches }),
  setServerResources: (id: number, resources: { memory: string; cpu: string }) =>
    req<Server>("PATCH", `/api/servers/${id}`, { resources }),
  setServerPorts: (id: number, ports: { port: number; protocol: string; primary: boolean }[]) =>
    req<Server>("PATCH", `/api/servers/${id}`, { ports }),
  // A reinstall can also move the server to another template (owner or admin)
  // and/or another of the template's images. reset lists the new template's
  // variables whose current value was not carried over.
  reinstallServer: (id: number, body: ReinstallRequest) =>
    req<ReinstallResult>("POST", `/api/servers/${id}/reinstall`, body),
  stats: (id: number) => req<ServerStats>("GET", `/api/servers/${id}/stats`),
  installLog: (id: number) => req<InstallLog>("GET", `/api/servers/${id}/install-log`),

  schedules: (id: number) => req<Schedule[]>("GET", `/api/servers/${id}/schedules`),
  createSchedule: (id: number, body: ScheduleInput) =>
    req<Schedule>("POST", `/api/servers/${id}/schedules`, body),
  // PATCH edits what it is sent and leaves the rest alone, so the body is
  // partial. Sending the whole schedule to flip `enabled` also re-submits its
  // task chain, which a subuser may not be allowed to write even when they are
  // allowed to switch it off.
  updateSchedule: (id: number, sid: number, body: Partial<ScheduleInput>) =>
    req<Schedule>("PATCH", `/api/servers/${id}/schedules/${sid}`, body),
  deleteSchedule: (id: number, sid: number) =>
    req<void>("DELETE", `/api/servers/${id}/schedules/${sid}`),

  backupConfig: () => req<BackupConfig>("GET", "/api/backup-config"),
  // A warning comes back when the target was saved without being checked.
  setBackupConfig: (body: BackupConfigInput) =>
    req<{ warning?: string } | undefined>("PUT", "/api/backup-config", body),
  backups: (id: number) => req<Backup[]>("GET", `/api/servers/${id}/backups`),
  createBackup: (id: number) => req<Backup>("POST", `/api/servers/${id}/backups`),
  // databases loads the backup's databases back too (the databases permission).
  restoreBackup: (id: number, bid: number, databases = false) =>
    req<Backup>("POST", `/api/servers/${id}/backups/${bid}/restore`, databases ? { databases } : undefined),
  deleteBackup: (id: number, bid: number) =>
    req<void>("DELETE", `/api/servers/${id}/backups/${bid}`),

  // Multi-tenant.
  suspend: (id: number) => req<void>("POST", `/api/servers/${id}/suspend`),
  unsuspend: (id: number) => req<void>("POST", `/api/servers/${id}/unsuspend`),
  access: (id: number) => req<ServerAccess[]>("GET", `/api/servers/${id}/access`),
  grantAccess: (id: number, username: string, permissions: string[]) =>
    req<void>("POST", `/api/servers/${id}/access`, { username, permissions }),
  revokeAccess: (id: number, uid: number) =>
    req<void>("DELETE", `/api/servers/${id}/access/${uid}`),
  invites: (id: number) => req<ServerInvite[]>("GET", `/api/servers/${id}/invites`),
  invite: (id: number, email: string, permissions: string[]) =>
    req<ServerInvite>("POST", `/api/servers/${id}/invites`, { email, permissions }),
  withdrawInvite: (id: number, iid: number) =>
    req<void>("DELETE", `/api/servers/${id}/invites/${iid}`),
  // An invitation link (#invite=<token>): what it offers, then accepting it
  // from the account signed in or from a new one.
  inspectInvite: (token: string) => req<InviteInfo>("POST", "/api/invites/inspect", { token }),
  acceptInvite: (token: string) =>
    req<{ serverId: number }>("POST", "/api/invites/accept", { token }),
  registerFromInvite: (token: string, username: string, password: string) =>
    req<{ user: User; serverId: number }>("POST", "/api/invites/register", { token, username, password }),
  // The log endpoints page with a cursor: `before` is the id of the oldest row
  // already held. Without it only the newest entries were ever reachable, which
  // makes an audit log useless for looking up last week.
  serverAudit: (id: number, before?: number) =>
    req<AuditEntry[]>("GET", `/api/servers/${id}/audit${before ? `?before=${before}` : ""}`),
  globalAudit: (before?: number) =>
    req<AuditEntry[]>("GET", `/api/audit${before ? `?before=${before}` : ""}`),

  users: () => req<User[]>("GET", "/api/users"),
  createUser: (body: Record<string, unknown>) => req<User>("POST", "/api/users", body),
  updateUser: (uid: number, body: Record<string, unknown>) =>
    req<User>("PATCH", `/api/users/${uid}`, body),
  deleteUser: (uid: number) => req<void>("DELETE", `/api/users/${uid}`),
  setUserAdminRole: (uid: number, roleId: number | null) =>
    req<User>("PUT", `/api/users/${uid}/admin-role`, { roleId }),
  changePassword: (oldPassword: string, newPassword: string, code?: string) =>
    req<void>("POST", "/api/me/password", { oldPassword, newPassword, code }),

  // Admin roles (scoped admin permission bundles; superadmin only).
  adminPermissions: () => req<AdminPermInfo[]>("GET", "/api/admin-permissions"),
  adminRoles: () => req<AdminRole[]>("GET", "/api/admin-roles"),
  createAdminRole: (body: { name: string; description: string; permissions: string[] }) =>
    req<AdminRole>("POST", "/api/admin-roles", body),
  updateAdminRole: (rid: number, body: { name: string; description: string; permissions: string[] }) =>
    req<AdminRole>("PUT", `/api/admin-roles/${rid}`, body),
  deleteAdminRole: (rid: number) => req<void>("DELETE", `/api/admin-roles/${rid}`),

  // Two-factor authentication (opt-in TOTP).
  securitySettings: () =>
    req<SecuritySettings>("GET", "/api/security-settings"),
  // Changes only the fields given.
  setSecuritySettings: (body: { requireTwoFactor?: string; inviteSignup?: boolean }) =>
    req<{ requireTwoFactor: string; inviteSignup: boolean }>("PUT", "/api/security-settings", body),
  setup2FA: () => req<{ secret: string; uri: string }>("POST", "/api/me/2fa/setup"),
  enable2FA: (code: string, password: string) =>
    req<{ recoveryCodes: string[] }>("POST", "/api/me/2fa/enable", { code, password }),
  disable2FA: (code: string) => req<void>("POST", "/api/me/2fa/disable", { code }),
  adminDisable2FA: (uid: number) => req<void>("POST", `/api/users/${uid}/2fa/disable`),

  apiKeys: () => req<APIKey[]>("GET", "/api/apikeys"),
  createAPIKey: (name: string) =>
    req<{ key: APIKey; token: string }>("POST", "/api/apikeys", { name }),
  deleteAPIKey: (kid: number) => req<void>("DELETE", `/api/apikeys/${kid}`),

  transferServer: (id: number, targetCluster: number) =>
    req<{ result: string }>("POST", `/api/servers/${id}/transfer`, { targetCluster }),
  // The controller undoes it on its next tick, so this returns as soon as the
  // request is recorded rather than when the move is actually unwound.
  cancelTransfer: (id: number) =>
    req<TransferState>("DELETE", `/api/servers/${id}/transfer`),

  // Multi-cluster.
  clusters: () => req<Cluster[]>("GET", "/api/clusters"),
  clusterSetupManifest: () => req<ClusterSetup>("GET", "/api/clusters/setup-manifest"),
  createCluster: (name: string, kubeconfig: string) =>
    req<Cluster>("POST", "/api/clusters", { name, kubeconfig }),
  updateCluster: (
    id: number,
    body: { name?: string; kubeconfig?: string; defaultStorageClass?: string; endpointHost?: string },
  ) => req<Cluster>("PATCH", `/api/clusters/${id}`, body),
  deleteCluster: (id: number) => req<void>("DELETE", `/api/clusters/${id}`),
  testCluster: (id: number) => req<Cluster>("POST", `/api/clusters/${id}/test`),
  clusterNodes: (id: number) => req<ClusterNode[]>("GET", `/api/clusters/${id}/nodes`),
  clusterStorageClasses: (id: number) =>
    req<StorageClassInfo[]>("GET", `/api/clusters/${id}/storageclasses`),

  // File manager. Content read/write use raw bodies (not JSON), so they bypass
  // the req() helper; the browser sends a same-origin Origin so CSRF passes.
  listFiles: (id: number, path: string) =>
    req<FileEntry[]>("GET", `/api/servers/${id}/files?path=${encodeURIComponent(path)}`),
  readFile: async (id: number, path: string): Promise<ArrayBuffer> => {
    const res = await fetch(`/api/servers/${id}/files/content?path=${encodeURIComponent(path)}`, {
      credentials: "include",
    });
    if (!res.ok) throw await refused(res);
    return res.arrayBuffer();
  },
  writeFile: async (id: number, path: string, body: BodyInit): Promise<void> => {
    const res = await fetch(`/api/servers/${id}/files/content?path=${encodeURIComponent(path)}`, {
      method: "PUT",
      credentials: "include",
      headers: { "Content-Type": "application/octet-stream" },
      body,
    });
    if (!res.ok) throw await refused(res);
  },
  // createFile makes an empty file, and is refused (409 file_exists) when the
  // path is taken.
  createFile: (id: number, path: string) =>
    req<void>("PUT", `/api/servers/${id}/files/content?create=1&path=${encodeURIComponent(path)}`),
  // Upload an archive (world, modpack, a backup from another panel) and extract it into a
  // directory. format is "zip" or "tar" (covers .tar.gz/.tgz/.tar.bz2/.tar.xz).
  extractArchive: async (id: number, path: string, format: "zip" | "tar", file: File): Promise<void> => {
    const res = await fetch(
      `/api/servers/${id}/files/extract?path=${encodeURIComponent(path)}&format=${format}`,
      { method: "POST", credentials: "include", headers: { "Content-Type": "application/octet-stream" }, body: file },
    );
    if (!res.ok) throw await refused(res);
  },
  // Uploads in pieces: start one, send its pieces, finish it. See upload.ts.
  uploads: (id: number) => req<FileUpload[]>("GET", `/api/servers/${id}/uploads`),
  startUpload: (id: number, body: { path: string; size: number; kind: "file" | "archive"; format?: string }) =>
    req<FileUpload>("POST", `/api/servers/${id}/uploads`, body),
  upload: (id: number, uid: string) => req<FileUpload>("GET", `/api/servers/${id}/uploads/${uid}`),
  // A 409 carries { received } in the error's data: where the upload really is.
  uploadPiece: async (id: number, uid: string, offset: number, piece: Blob, signal?: AbortSignal): Promise<{ received: number }> => {
    const res = await fetch(`/api/servers/${id}/uploads/${uid}?offset=${offset}`, {
      method: "PUT",
      credentials: "include",
      headers: { "Content-Type": "application/octet-stream" },
      body: piece,
      signal,
    });
    if (!res.ok) throw await refused(res);
    return (await res.json()) as { received: number };
  },
  completeUpload: (id: number, uid: string) => req<void>("POST", `/api/servers/${id}/uploads/${uid}/complete`),
  cancelUpload: (id: number, uid: string) => req<void>("DELETE", `/api/servers/${id}/uploads/${uid}`),
  mkdir: (id: number, path: string) =>
    req<void>("POST", `/api/servers/${id}/files/mkdir?path=${encodeURIComponent(path)}`),
  renameFile: (id: number, path: string, to: string) =>
    req<void>("POST", `/api/servers/${id}/files/rename?path=${encodeURIComponent(path)}&to=${encodeURIComponent(to)}`),
  deleteFile: (id: number, path: string) =>
    req<void>("DELETE", `/api/servers/${id}/files?path=${encodeURIComponent(path)}`),
  // Copy a file or folder beside itself ("name copy.ext"); returns the new name.
  copyFile: (id: number, path: string) =>
    req<{ name: string }>("POST", `/api/servers/${id}/files/copy`, { path }),
  // Bulk actions on entries of one folder (root, relative to the data root).
  deleteFiles: (id: number, root: string, files: string[]) =>
    req<void>("POST", `/api/servers/${id}/files/delete`, { root, files }),
  moveFiles: (id: number, root: string, files: string[], destination: string) =>
    req<void>("POST", `/api/servers/${id}/files/move`, { root, files, destination }),
  compressFiles: (id: number, root: string, files: string[]) =>
    req<{ name: string }>("POST", `/api/servers/${id}/files/compress`, { root, files }),
  // Extract an archive already on the server into its own folder.
  decompressFile: (id: number, path: string) =>
    req<void>("POST", `/api/servers/${id}/files/decompress`, { path }),
  fileDownloadUrl: (id: number, path: string) =>
    `/api/servers/${id}/files/content?path=${encodeURIComponent(path)}&download=1`,
  fileArchiveUrl: (id: number, path: string) =>
    `/api/servers/${id}/files/archive?path=${encodeURIComponent(path)}`,

  // SSH keys (for SFTP auth) + per-server SFTP.
  sshKeys: () => req<SSHKey[]>("GET", "/api/me/sshkeys"),
  addSSHKey: (name: string, publicKey: string) =>
    req<SSHKey>("POST", "/api/me/sshkeys", { name, publicKey }),
  deleteSSHKey: (kid: number) => req<void>("DELETE", `/api/me/sshkeys/${kid}`),
  sftpInfo: (id: number) => req<SFTPInfo>("GET", `/api/servers/${id}/sftp`),
  setSFTP: (id: number, enabled: boolean) =>
    req<Server>("PATCH", `/api/servers/${id}`, { sftp: { enabled } }),
  setEULA: (id: number, eulaAccepted: boolean) =>
    req<Server>("PATCH", `/api/servers/${id}`, { eulaAccepted }),

  // Database hosts (admin) + per-server databases.
  databaseHosts: () => req<DatabaseHost[]>("GET", "/api/database-hosts"),
  createDatabaseHost: (body: Record<string, unknown>) =>
    req<DatabaseHost>("POST", "/api/database-hosts", body),
  updateDatabaseHost: (hid: number, body: Record<string, unknown>) =>
    req<DatabaseHost>("PATCH", `/api/database-hosts/${hid}`, body),
  deleteDatabaseHost: (hid: number) => req<void>("DELETE", `/api/database-hosts/${hid}`),
  testDatabaseHost: (hid: number) => req<DatabaseHost>("POST", `/api/database-hosts/${hid}/test`),
  serverDatabaseHosts: (id: number) =>
    req<{ id: number; name: string; kind: string; full: boolean }[]>("GET", `/api/servers/${id}/database-hosts`),
  serverDatabases: (id: number) => req<ServerDatabase[]>("GET", `/api/servers/${id}/databases`),
  createServerDatabase: (id: number, hostId: number) =>
    req<ServerDatabase>("POST", `/api/servers/${id}/databases`, { hostId }),
  getServerDatabase: (id: number, dbid: number) =>
    req<ServerDatabase>("GET", `/api/servers/${id}/databases/${dbid}`),
  rotateServerDatabase: (id: number, dbid: number) =>
    req<ServerDatabase>("POST", `/api/servers/${id}/databases/${dbid}/rotate`),
  deleteServerDatabase: (id: number, dbid: number) =>
    req<void>("DELETE", `/api/servers/${id}/databases/${dbid}`),
  // Loads an SQL file of the server's (path from its data directory) into the
  // database, emptied first unless wipe is false. The server must be stopped.
  importDatabase: (id: number, dbid: number, path: string, wipe: boolean) =>
    req<DatabaseImport>("POST", `/api/servers/${id}/databases/${dbid}/import`, { path, wipe }),
  cancelDatabaseImport: (id: number, dbid: number) =>
    req<void>("DELETE", `/api/servers/${id}/databases/${dbid}/import`),

  // Notifications.
  channels: () => req<NotificationChannel[]>("GET", "/api/notifications/channels"),
  serverChannels: (id: number) =>
    req<NotificationChannel[]>("GET", `/api/servers/${id}/notifications`),
  createChannel: (body: ChannelInput) =>
    req<NotificationChannel>("POST", "/api/notifications/channels", body),
  updateChannel: (nid: number, body: Partial<ChannelInput>) =>
    req<NotificationChannel>("PATCH", `/api/notifications/channels/${nid}`, body),
  deleteChannel: (nid: number) =>
    req<void>("DELETE", `/api/notifications/channels/${nid}`),
  testChannel: (nid: number) =>
    req<void>("POST", `/api/notifications/channels/${nid}/test`),
  events: () => req<EventEntry[]>("GET", "/api/events"),
  serverEvents: (id: number, before?: number) =>
    req<EventEntry[]>("GET", `/api/servers/${id}/events${before ? `?before=${before}` : ""}`),
};

export interface CreateServerRequest {
  name: string;
  template: string;
  image?: string;
  memory?: string;
  cpu?: string;
  storage?: { type: string; size?: string };
  ports?: { name?: string; port: number; protocol: string; primary?: boolean }[];
  env?: Record<string, string>;
  expose?: Expose;
  hibernation?: Hibernation;
  cluster?: string;
  start?: boolean;
  eulaAccepted?: boolean;
}

// consoleSocket opens the live console WebSocket for a server.
export function consoleSocket(id: number): WebSocket {
  const proto = location.protocol === "https:" ? "wss" : "ws";
  return new WebSocket(`${proto}://${location.host}/api/servers/${id}/console`);
}

export interface ConsoleMessage {
  type: "stdout" | "stdin" | "status" | "error";
  data: string;
  // On an "error" that has one, as in the API's answers.
  code?: string;
  params?: ErrorParams;
}

// consoleError says a console's error in the active language.
export function consoleError(m: ConsoleMessage, t: TFunc): string {
  const text = m.code ? ERROR_TEXTS.get(m.code) : undefined;
  return text ? text(t, m.params ?? {}) : m.data;
}
