import { withDetail } from "./errors";
import type { TFunc } from "./i18n";

// What the panel says for each code of a status, an operation or a line of the
// activity ("notes" beside the "message" of the API; internal/note). The
// server's own sentence is in English, for people reading the API and the
// webhooks. TestNoteCodes, in internal/api, fails when a code has no text here.
export interface Note {
  code: string;
  params?: Record<string, unknown>;
  cause?: Note[];
}

type Params = Record<string, string | number>;

// flat makes values the translator can place: a list is its items, a switch is
// there or not.
function flat(params: Note["params"]): Params {
  const out: Params = {};
  for (const [k, v] of Object.entries(params ?? {})) {
    if (Array.isArray(v)) {
      if (v.length) out[k] = v.join(", ");
    } else if (typeof v === "boolean") {
      if (v) out[k] = 1;
    } else if (typeof v === "string" || typeof v === "number") out[k] = v;
  }
  return out;
}

const extras = (_: TFunc, text: string, more: (string | number | undefined)[]) => [text, ...more.filter(Boolean)].join(", ");

const withDatabases = (t: TFunc, p: Params) => p.databases && t("with {databases}", p);

const size = (p: Params) => {
  let n = Number(p.bytes ?? 0);
  if (!n) return undefined;
  let unit = 0;
  const units = ["B", "KiB", "MiB", "GiB", "TiB"];
  for (; n >= 1024 && unit < units.length - 1; unit++) n /= 1024;
  return `${n < 10 && unit ? n.toFixed(1) : Math.round(n)} ${units[unit]}`;
};

const action = (t: TFunc, a: string) =>
  ({ start: t("Start"), stop: t("Stop"), restart: t("Restart"), kill: t("Kill"), command: t("Command"), backup: t("Backup") })[a] ?? a;

const texts: Record<string, (t: TFunc, p: Params) => string> = {
  access_granted: (t, p) => t("{username}: {permissions}", p),
  access_granted_by_invitation: (t, p) => t("{username}: {permissions} (invitation to {email})", p),
  access_revoked: (t, p) => (p.username ? String(p.username) : t("account #{user}", p)),
  admin_role_removed: (t, p) => t("{username}: none", p),
  backup_completed: (t, p) => extras(t, t("backup #{backup} completed", p), [size(p), withDatabases(t, p)]),
  backup_credentials_unreadable: (t, p) => withDetail(t, t("the stored backup credentials cannot be read"), p),
  backup_deletion_failed: (t) => t("snapshot deletion failed; retrying (the snapshot may already have been removed)"),
  backup_failed: (t, p) => t("backup #{backup} failed", p),
  backup_keep_last: (t, p) => t("keeps the last {count}", p),
  backup_other_target: (t) => t("this backup was made to another backup target than the current one, which doesn't hold it: point the backup settings back at the target it was made to first"),
  backup_target_set: (t, p) => extras(t, String(p.target), [p.credentials && t("new credentials"), p.password && t("new repository password"), p.image && t("runner image {image}", p)]),
  backup_without_dump: (t, p) => t("the backup holds no dump of database {database}", p),
  backups_not_configured: (t) => t("backups are not configured"),
  cluster_new_kubeconfig: (t, p) => t("{cluster} (new kubeconfig)", p),
  container_config_failed: (t, p) => withDetail(t, t("{container} cannot be configured", p), p),
  container_crash_loop: (t) => t("the container keeps stopping right after it starts (CrashLoopBackOff)"),
  container_create_failed: (t, p) => withDetail(t, t("{container} cannot be created", p), p),
  container_exited: (t, p) => t("container exited (code {exitCode}) and was restarted: {restarts} so far", p),
  container_restarted: (t, p) => t("container restarted: {restarts} so far", p),
  container_waiting: (_, p) => String(p.detail),
  database_host_gone: (t, p) => t("the host of database {database} no longer exists", p),
  database_host_image: (t, p) => t("{host} (image {image})", p),
  database_not_dumped: (t, p) => withDetail(t, t("database {database} could not be dumped", p), p),
  database_not_emptied: (t, p) => withDetail(t, t("database {database} could not be emptied", p), p),
  database_not_listed: (t, p) => withDetail(t, t("could not list what database {database} holds", p), p),
  database_not_loaded: (t, p) => withDetail(t, t("database {database} could not be loaded, and holds part of the backup", p), p),
  database_password_unreadable: (t, p) => withDetail(t, t("the password of database {database} cannot be read", p), p),
  database_passwords_known: (t) => t("could read the passwords of the server's databases: rotate them"),
  database_unreachable: (t, p) => withDetail(t, t("could not connect to database {database}", p), p),
  databases_not_restored: (t, p) => t("not restored, the server no longer has them: {databases}", p),
  dumps_limit: (t, p) => t("the dumps of the server's databases take more than {limit}, the most a backup or a restore may use", p),
  email_cleared: (t) => t("address removed"),
  email_confirmation_sent: (t, p) => t("confirmation sent to {email}", p),
  email_confirmed: (t, p) => t("confirmed {email}", p),
  file_operation_failed: (t, p) => t("{text} (failed, may be partly done)", { text: p.detail ?? "" }).trim(),
  files_selected: (t, p) => {
    const files = p.more ? t("{files} and {more} more", p) : String(p.files);
    const from = p.folder ? `${p.folder}/ ${files}` : files;
    return p.to ? `${from} -> ${p.to}` : from;
  },
  game_exited: (t, p) => (p.outOfMemory ? t("the game exited with code {exitCode}, out of memory: give it more memory", p) : t("the game exited with code {exitCode}", p)),
  game_out_of_memory: (t, p) => (p.outOfMemory ? t("the game ran out of memory (OOMKilled): give it more memory") : t("the game ran out of memory (OOMKilled)")),
  ignore_file_invalid: (t, p) => withDetail(t, t("every file was copied: {file} was not applied", p), p),
  ignore_file_unreadable: (t, p) => withDetail(t, t("every file was copied: {file} could not be read", p), p),
  image_name_invalid: (t, p) => t("the image name {image} for {container} is not valid", p),
  image_pull_failed: (t, p) => {
    const why: Record<string, string> = {
      missing: t("the image or its tag does not exist"),
      denied: t("the registry refused access (a private image?)"),
      rate_limited: t("the registry's rate limit was reached"),
      unreachable: t("the registry cannot be reached"),
    };
    const text = t("the image {image} for {container} cannot be downloaded; it is retried", p);
    const detail = why[p.reason] ?? p.detail;
    return detail ? t("{text}: {detail}", { text, detail }) : text;
  },
  import_completed: (t, p) => t("{file} loaded into database {database}", p),
  import_database_gone: (t) => t("the database it was to load no longer exists"),
  import_failed: (t, p) => t("loading {file} into database {database} failed", p),
  import_file_missing: (t, p) => t("{file} is not in the server's files", p),
  import_file_not_gzip: (t, p) => t("{file} is not a gzip file, or it is damaged", p),
  import_file_not_regular: (t, p) => t("{file} is not a file", p),
  import_file_outside: (t, p) => t("{file} leads outside the server's files", p),
  import_file_unreadable: (t, p) => t("{file} cannot be read", p),
  import_requested: (t, p) => (p.wipe ? t("{file} into {database}, emptied first", p) : t("{file} into {database}", p)),
  import_server_running: (t, p) => t("it never started: the server was still running {minutes} min after the request, so nothing was imported", p),
  import_stopped: (t, p) => withDetail(t, t("the import stopped, and database {database} holds part of the file", p), p),
  install_step_failed: (t, p) => {
    const text = p.attempt ? t("{step} failed with code {exitCode} (attempt {attempt})", p) : t("{step} failed with code {exitCode}", p);
    return withDetail(t, text, p);
  },
  install_step_running: (t, p) => t("running {step}", p),
  job_failed: (t) => t("the operation failed without saying why"),
  job_missing: (t) => t("the operation's Job is missing; an administrator must inspect and drain its pods before releasing the server (the operation will not be replayed)"),
  job_missing_pods_remain: (t) => t("the operation's Job is missing but its pods remain; an administrator must recover the Job before releasing the server"),
  job_output: (_, p) => String(p.detail),
  job_replaced: (t) => t("the operation's Job was replaced; an administrator must inspect its pods before releasing the server"),
  job_unreadable: (t) => t("the stored operation cannot be read; an administrator has to step in"),
  link_ended: (t, p) => t("no longer {server}", p),
  link_from_added: (t, p) => t("now reached by {server}", p),
  link_from_ended: (t, p) => t("no longer reached by {server}", p),
  namespaces_orphaned: (t, p) => {
    const names = p.more ? t("{files} and {more} more", { files: p.names, more: p.more }) : String(p.names);
    const text = t("{count} of {total} server namespaces have no server in the database: {names}", { ...p, names });
    const next: Record<string, string> = {
      kept: t("That is too many to delete on its own, so none is deleted. If the database was restored from a backup, they are not orphans: delete the namespaces by hand once you are sure."),
      waiting: t("Each is deleted, volume included, after {delay} unless its server comes back.", p),
      deleted: t("Each is deleted, volume included."),
    };
    return `${text}. ${next[p.outcome] ?? ""}`.trim();
  },
  network_updated: (t, p) => extras(t, t("published as {expose}, ports: {ports}", p), [p.nodePorts && t("node ports chosen: {nodePorts}", p)]),
  no_node_for_data: (t, p) => withDetail(t, t("no node can hold its data"), p),
  no_node_for_game: (t, p) => withDetail(t, t("no node can run it"), p),
  node_not_responding: (t, p) => t("the node {node}, which holds its data, is not responding", p),
  node_ports_exhausted: (t, p) => t("no node port is left for this server's {object}; an administrator can widen the panel's range, or free some", p),
  object_failed: (t, p) => t("this server's {object} could not be put in place; the controller retries and logs why", p),
  object_refused: (t, p) => withDetail(t, t("Kubernetes refused this server's {object}", p), p),
  operation_cancelled: (t, p) => t("#{backup} (cancelled before it started)", p),
  operation_evicted: (t, p) => withDetail(t, t("the node stopped it"), p),
  operation_memory_limit: (t, p) => t("it needed more than {limit} of memory, the most it may use", p),
  operation_server_suspended: (t) => t("it never started: the server was suspended first"),
  pod_refused: (t, p) => withDetail(t, t("the cluster refuses to create its pod"), p),
  port_moved: (t, p) => t("port {port} is published on node port {nodePort}: the cluster had already given node port {taken} to another Service", p),
  power_requested: (t, p) => action(t, String(p.action)),
  reinstall_requested: (t, p) =>
    [
      p.template && t("template {from} -> {to}", { from: p.fromTemplate, to: p.template }),
      p.fromImage ? t("image {from} -> {to}", { from: p.fromImage, to: p.image }) : p.image && t("image {image}", p),
      p.wipe ? t("files deleted") : t("files kept"),
      p.keep && t("except {files}", { files: p.keep }),
      p.startupDropped && t("its own startup command dropped"),
      p.reset && t("reset to the template's defaults: {vars}", { vars: p.reset }),
    ].filter(Boolean).join(", "),
  repository_password_wrong: (t) => t("the repository password does not open this server's backups: they were made with another one"),
  restarting: (t) => t("restarting: the game is stopped first, and starts again once it is down"),
  restore_completed: (t, p) => extras(t, t("restored backup #{backup}", p), [withDatabases(t, p)]),
  restore_exclusions_unreadable: (t, p) => withDetail(t, t("nothing was restored: the paths backup #{backup} left out could not be read back", p), p),
  restore_failed: (t, p) => t("restoring backup #{backup} failed", p),
  restore_requested: (t, p) => (p.databases ? t("from #{backup}, with its databases", p) : t("from #{backup}", p)),
  restore_volume_busy: (t, p) => t("it never started: the server's data was still in use {minutes} min after the request, so nothing was restored", p),
  restored_backup_gone: (t) => t("the backup it restores no longer exists"),
  schedule_crashed: (t, p) => withDetail(t, t("the schedule stopped on an internal error"), p),
  schedule_empty: (t) => t("error: no tasks"),
  schedule_overdue: (t, p) => t("the controller restarted mid-chain and the rest was {minutes} min overdue; not run", p),
  schedule_ran: (t, p) => t("“{schedule}”", p),
  schedule_resumed: (t) => t("carried on after the controller restarted"),
  schedule_saved: (t, p) => extras(t, `${p.schedule} (${p.tasks} @ ${p.cron})`, [p.disabled && t("disabled")]),
  schedule_server_deleted: (t) => t("removed (server deleted)"),
  schedule_server_unreadable: (t, p) => withDetail(t, t("the server could not be read"), p),
  schedule_task: (t, p) => `#${p.step} ${action(t, String(p.action))}`,
  scratch_limit: (t, p) => t("Kubernetes stopped the game: it wrote more than {limit} outside the server's files (/tmp, for one); an administrator can change this limit", p),
  server_crashed: (t, p) => (p.restarts ? t("crashed (restarts: {restarts})", p) : t("crashed")),
  server_hibernated: (t) => t("hibernated after inactivity"),
  server_not_found: (t) => t("server not found"),
  server_out_of_memory: (t, p) => t("ran out of memory (OOMKilled) and was restarted: {restarts} so far", p),
  server_running: (t) => t("is up and running"),
  server_stopped: (t) => t("is stopped"),
  sftp_no_image: (t) => t("SFTP is enabled but no system image is configured (set QUETZAL_IMAGE); SFTP will not start"),
  sftp_port_moved: (t, p) => t("SFTP is published on node port {nodePort}: the cluster had already given node port {taken} to another Service", p),
  startup_from_template: (t) => t("back to the template's"),
  startup_line_awaited: (t, p) => t("waiting for {lines} in the console, for up to {minutes} min", p),
  startup_line_invalid: (t, p) => withDetail(t, t("the template's startup line is invalid, so the server is not checked for it"), p),
  startup_line_missed: (t, p) => t("the console never showed {lines} within {minutes} min of starting; the template's startup line may be out of date", p),
  startup_line_not_awaited: (t, p) => t("the console did not show {lines} when this server last started, so it is not waited for this time; the template's startup line may be out of date", p),
  stop_failed: (t) => t("this server's game could not be stopped and may still be running; the controller retries and logs why"),
  stop_refused: (t, p) => withDetail(t, t("Kubernetes refused to stop this server's game, which may still be running"), p),
  store_bucket_missing: (t) => t("the bucket does not exist: create it on the object store, or correct its name in the backup settings"),
  store_certificate_untrusted: (t) => t("the backup job does not trust the object store's TLS certificate"),
  store_keys_refused: (t) => t("the object store refused the backup keys: check the access key and secret key in the backup settings"),
  store_name_unresolved: (t) => t("the object store's name does not resolve from the cluster: check the endpoint in the backup settings"),
  store_plain_http: (t) => t("the object store answers in plain HTTP while the backup settings ask for TLS"),
  store_refused_connection: (t) => t("the object store refused the connection: it is not running, or the backup settings give the wrong address or port"),
  store_unreachable: (t) => t("the object store did not answer: a firewall or a network policy between the cluster and it may drop the traffic, or the backup settings give the wrong address"),
  task_backup_deleted: (t) => t("the backup was deleted before it finished"),
  task_backup_failed: (t) => t("the backup failed"),
  task_backup_unfinished: (t, p) => t("the backup had not finished after {hours} h", p),
  task_failed: (t, p) => withDetail(t, t("error"), p),
  task_ok: (t) => t("ok"),
  task_server_unavailable: (t) => t("error: server unavailable"),
  task_skipped_suspended: (t) => t("skipped (server suspended)"),
  task_skipped_transfer: (t) => t("skipped (the server is being transferred to another cluster)"),
  task_unknown: (t) => t("error: unknown action"),
  template_copied: (t, p) => t("{template} (copy of {source})", p),
  template_replaced: (t, p) => t("{template} (replaced version {version})", p),
  template_updated: (t, p) => t("its template was updated (version {version}): the server takes it at its next restart", p),
  transfer_backup_failed: (t) => t("the backup failed"),
  transfer_backup_lost: (t) => t("the record of its backup was lost"),
  transfer_cancel_requested: (t) => t("cancellation requested"),
  transfer_cancelled: (t) => t("transfer cancelled"),
  transfer_cancelling: (t) => t("cancelling"),
  transfer_completed: (t, p) => t("transfer to cluster {cluster} complete", p),
  transfer_copy_deleted: (t, p) => t("the old copy on cluster {cluster} is gone", p),
  transfer_copy_left: (t, p) => t("the old copy on cluster {cluster} could not be deleted yet; it is stopped, and the controller goes on trying", p),
  transfer_requested: (t, p) => t("to cluster {cluster}", p),
  transfer_restore_failed: (t) => t("the restore failed"),
  transfer_restore_lost: (t) => t("the record of its restore was lost"),
  transfer_same_cluster: (t) => t("both are the same cluster, registered twice"),
  turned_off: (t) => t("turned off"),
  turned_on: (t) => t("turned on"),
  two_factor_policy: (t, p) => ({ off: t("turned off"), admins: t("administrators"), all: t("everyone") })[String(p.policy)] ?? String(p.policy),
  user_created_by_invitation: (t, p) => t("{username} (invitation to {email})", p),
  user_deleted_reassigned: (t, p) => t("{username} (servers handed to {to}: {servers})", p),
  woken_by_connection: (t) => t("by a player's connection"),
};

const NOTE_TEXTS = new Map(Object.entries(texts));

const known = (notes: Note[]): boolean => notes.every((n) => NOTE_TEXTS.has(n.code) && known(n.cause ?? []));

function say(t: TFunc, notes: Note[]): string {
  return notes
    .map((n) => {
      const cause = say(t, n.cause ?? []);
      const p = flat(n.params);
      if (n.code === "file_operation_failed" && cause) return texts.file_operation_failed(t, { detail: cause });
      const text = texts[n.code](t, p);
      const said = cause ? t("{text}: {detail}", { text, detail: cause }) : text;
      return p.aborted ? `${said} (${t("chain aborted")})` : said;
    })
    .join("; ");
}

// noteText is a message in the reader's language. It is the server's own when
// there are no notes (a row from before them, a bare name) or when one is newer
// than this panel: half a message would pass for the whole of it.
export function noteText(t: TFunc, message: string | undefined, notes?: Note[]): string {
  return notes?.length && known(notes) ? say(t, notes) : (message ?? "");
}
