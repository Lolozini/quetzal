
CREATE TABLE public.admin_roles (
    id bigint NOT NULL,
    created_at timestamp with time zone,
    updated_at timestamp with time zone,
    name character varying(190),
    description text,
    permissions text
);

CREATE SEQUENCE public.admin_roles_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE public.admin_roles_id_seq OWNED BY public.admin_roles.id;

CREATE TABLE public.api_keys (
    id bigint NOT NULL,
    created_at timestamp with time zone,
    user_id bigint,
    name text,
    prefix text,
    hash character varying(64),
    last_used_at timestamp with time zone
);

CREATE SEQUENCE public.api_keys_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE public.api_keys_id_seq OWNED BY public.api_keys.id;

CREATE TABLE public.audit_entries (
    id bigint NOT NULL,
    created_at timestamp with time zone,
    user_id bigint,
    username text,
    server_id bigint,
    action text,
    detail text
);

CREATE SEQUENCE public.audit_entries_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE public.audit_entries_id_seq OWNED BY public.audit_entries.id;

CREATE TABLE public.backup_configs (
    id bigint NOT NULL,
    updated_at timestamp with time zone,
    endpoint text,
    bucket text,
    prefix text,
    region text,
    use_ssl boolean,
    access_key_enc text,
    secret_key_enc text,
    repo_password_enc text,
    keep_last bigint,
    runner_image text
);

CREATE SEQUENCE public.backup_configs_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE public.backup_configs_id_seq OWNED BY public.backup_configs.id;

CREATE TABLE public.backups (
    id bigint NOT NULL,
    created_at timestamp with time zone,
    completed_at timestamp with time zone,
    server_id bigint,
    direction text,
    phase text,
    source_id bigint,
    size_bytes bigint,
    message text,
    job_name text,
    job_spec text,
    job_uid text,
    cluster_id bigint,
    forgotten boolean,
    target character varying(32),
    databases text,
    with_databases boolean,
    ignored text,
    "full" boolean,
    database_id bigint,
    path text,
    wipe boolean
);

CREATE SEQUENCE public.backups_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE public.backups_id_seq OWNED BY public.backups.id;

CREATE TABLE public.clusters (
    id bigint NOT NULL,
    created_at timestamp with time zone,
    updated_at timestamp with time zone,
    slug character varying(190),
    name text,
    in_cluster boolean,
    kubeconfig_enc text,
    default_storage_class text,
    endpoint_host text,
    reachable boolean,
    version text,
    node_count bigint,
    last_checked_at timestamp with time zone,
    status_message text
);

CREATE SEQUENCE public.clusters_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE public.clusters_id_seq OWNED BY public.clusters.id;

CREATE TABLE public.database_hosts (
    id bigint NOT NULL,
    created_at timestamp with time zone,
    updated_at timestamp with time zone,
    name text,
    kind character varying(16),
    host text,
    port bigint,
    connect_host text,
    connect_port bigint,
    admin_user text,
    admin_password_enc text,
    tls_mode character varying(16),
    tls_ca text,
    max_databases bigint,
    address_trusted boolean,
    cluster_id bigint,
    namespace text,
    image text,
    storage_size text,
    reachable boolean,
    status_message text,
    last_checked_at timestamp with time zone
);

CREATE SEQUENCE public.database_hosts_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE public.database_hosts_id_seq OWNED BY public.database_hosts.id;

CREATE TABLE public.email_confirmations (
    id bigint NOT NULL,
    user_id bigint,
    email character varying(190),
    token_hash character varying(64),
    expires_at timestamp with time zone,
    created_at timestamp with time zone
);

CREATE SEQUENCE public.email_confirmations_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE public.email_confirmations_id_seq OWNED BY public.email_confirmations.id;

CREATE TABLE public.events (
    id bigint NOT NULL,
    created_at timestamp with time zone,
    type character varying(64),
    server_id bigint,
    user_id bigint,
    username text,
    owner_id bigint,
    message text,
    data text
);

CREATE SEQUENCE public.events_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE public.events_id_seq OWNED BY public.events.id;

CREATE TABLE public.file_uploads (
    id character varying(32) NOT NULL,
    created_at timestamp with time zone,
    server_id bigint,
    user_id bigint,
    path text,
    kind character varying(16),
    format character varying(8),
    size bigint,
    expires_at timestamp with time zone,
    locked_until timestamp with time zone
);

CREATE TABLE public.notification_channels (
    id bigint NOT NULL,
    created_at timestamp with time zone,
    updated_at timestamp with time zone,
    name text,
    type character varying(32),
    enabled boolean,
    server_id bigint,
    events text,
    config_enc text,
    failure_streak bigint,
    last_error character varying(512),
    last_error_at timestamp with time zone,
    last_delivery_at timestamp with time zone
);

CREATE SEQUENCE public.notification_channels_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE public.notification_channels_id_seq OWNED BY public.notification_channels.id;

CREATE TABLE public.password_resets (
    id bigint NOT NULL,
    user_id bigint,
    token_hash character varying(64),
    expires_at timestamp with time zone,
    created_at timestamp with time zone
);

CREATE SEQUENCE public.password_resets_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE public.password_resets_id_seq OWNED BY public.password_resets.id;

CREATE TABLE public.port_allocations (
    id bigint NOT NULL,
    node_port integer,
    server_id bigint,
    port_name text
);

CREATE SEQUENCE public.port_allocations_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE public.port_allocations_id_seq OWNED BY public.port_allocations.id;

CREATE TABLE public.rate_counters (
    key character varying(190) NOT NULL,
    count bigint,
    reset_at timestamp with time zone
);

CREATE TABLE public.schedules (
    id bigint NOT NULL,
    created_at timestamp with time zone,
    updated_at timestamp with time zone,
    server_id bigint,
    name text,
    cron text,
    tasks text,
    action text,
    payload text,
    enabled boolean,
    timezone character varying(64),
    next_run timestamp with time zone,
    last_run timestamp with time zone,
    last_status text,
    run text,
    generation bigint DEFAULT 0 NOT NULL
);

CREATE SEQUENCE public.schedules_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE public.schedules_id_seq OWNED BY public.schedules.id;

CREATE TABLE public.server_accesses (
    id bigint NOT NULL,
    created_at timestamp with time zone,
    updated_at timestamp with time zone,
    server_id bigint,
    user_id bigint,
    permissions text
);

CREATE SEQUENCE public.server_accesses_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE public.server_accesses_id_seq OWNED BY public.server_accesses.id;

CREATE TABLE public.server_databases (
    id bigint NOT NULL,
    created_at timestamp with time zone,
    server_id bigint,
    host_id bigint,
    database_name text,
    username text,
    password_enc text,
    remote text
);

CREATE SEQUENCE public.server_databases_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE public.server_databases_id_seq OWNED BY public.server_databases.id;

CREATE TABLE public.server_invites (
    id bigint NOT NULL,
    created_at timestamp with time zone,
    server_id bigint,
    email character varying(254),
    permissions text,
    invited_by bigint,
    token_hash character varying(64),
    expires_at timestamp with time zone
);

CREATE SEQUENCE public.server_invites_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE public.server_invites_id_seq OWNED BY public.server_invites.id;

CREATE TABLE public.server_tombstones (
    namespace character varying(63) NOT NULL,
    slug character varying(64),
    removed_at timestamp with time zone
);

CREATE TABLE public.servers (
    id bigint NOT NULL,
    slug character varying(190),
    created_at timestamp with time zone,
    updated_at timestamp with time zone,
    display_name text,
    owner_id bigint,
    template_id bigint,
    template_version bigint,
    image text,
    image_pins text,
    startup text,
    namespace character varying(253),
    cluster_id bigint,
    desired_state text DEFAULT 'Stopped'::text,
    resources text,
    env text,
    secret_env_enc text,
    storage text,
    ports text,
    expose text,
    node_selector text,
    sftp text,
    reaches text,
    eula_accepted boolean,
    install_generation bigint,
    install_wipe boolean,
    install_keep text,
    reinstall_keep text,
    hibernation text,
    hibernated boolean,
    last_active_at timestamp with time zone,
    restart_requested_at timestamp with time zone,
    transfer text,
    status text
);

CREATE SEQUENCE public.servers_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE public.servers_id_seq OWNED BY public.servers.id;

CREATE TABLE public.sessions (
    token character varying(128) NOT NULL,
    user_id bigint,
    expires_at timestamp with time zone,
    created_at timestamp with time zone
);

CREATE TABLE public.settings (
    key character varying(128) NOT NULL,
    value text
);

CREATE TABLE public.sftp_cursors (
    server_id bigint NOT NULL,
    seen timestamp with time zone NOT NULL
);

CREATE TABLE public.ssh_keys (
    id bigint NOT NULL,
    created_at timestamp with time zone,
    user_id bigint,
    name text,
    public_key text,
    fingerprint text
);

CREATE SEQUENCE public.ssh_keys_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE public.ssh_keys_id_seq OWNED BY public.ssh_keys.id;

CREATE TABLE public.template_revisions (
    id bigint NOT NULL,
    template_id bigint,
    version bigint,
    data text
);

CREATE SEQUENCE public.template_revisions_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE public.template_revisions_id_seq OWNED BY public.template_revisions.id;

CREATE TABLE public.templates (
    id bigint NOT NULL,
    slug character varying(190),
    name text,
    author text,
    description text,
    category text,
    version bigint DEFAULT 1,
    created_at timestamp with time zone,
    updated_at timestamp with time zone,
    images text,
    variables text,
    startup text,
    done_lines text,
    wake_protocol text,
    done_regex text,
    stop_command text,
    stop_grace_seconds bigint,
    config_files text,
    install text,
    features text,
    file_denylist text,
    reinstall_keep text,
    console text,
    data_path text DEFAULT '/data'::text,
    ports text,
    security_context text
);

CREATE SEQUENCE public.templates_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE public.templates_id_seq OWNED BY public.templates.id;

CREATE TABLE public.users (
    id bigint NOT NULL,
    username character varying(190),
    password_hash text,
    email character varying(190),
    email_verified boolean,
    pending_email character varying(190),
    is_admin boolean,
    admin_role_id bigint,
    created_at timestamp with time zone,
    updated_at timestamp with time zone,
    max_servers bigint,
    max_memory_mb bigint,
    max_cpu_milli bigint,
    max_storage_mb bigint,
    totp_secret_enc text,
    totp_enabled boolean,
    last_totp_step bigint,
    recovery_codes text
);

CREATE SEQUENCE public.users_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;

ALTER SEQUENCE public.users_id_seq OWNED BY public.users.id;

ALTER TABLE ONLY public.admin_roles ALTER COLUMN id SET DEFAULT nextval('public.admin_roles_id_seq'::regclass);

ALTER TABLE ONLY public.api_keys ALTER COLUMN id SET DEFAULT nextval('public.api_keys_id_seq'::regclass);

ALTER TABLE ONLY public.audit_entries ALTER COLUMN id SET DEFAULT nextval('public.audit_entries_id_seq'::regclass);

ALTER TABLE ONLY public.backup_configs ALTER COLUMN id SET DEFAULT nextval('public.backup_configs_id_seq'::regclass);

ALTER TABLE ONLY public.backups ALTER COLUMN id SET DEFAULT nextval('public.backups_id_seq'::regclass);

ALTER TABLE ONLY public.clusters ALTER COLUMN id SET DEFAULT nextval('public.clusters_id_seq'::regclass);

ALTER TABLE ONLY public.database_hosts ALTER COLUMN id SET DEFAULT nextval('public.database_hosts_id_seq'::regclass);

ALTER TABLE ONLY public.email_confirmations ALTER COLUMN id SET DEFAULT nextval('public.email_confirmations_id_seq'::regclass);

ALTER TABLE ONLY public.events ALTER COLUMN id SET DEFAULT nextval('public.events_id_seq'::regclass);

ALTER TABLE ONLY public.notification_channels ALTER COLUMN id SET DEFAULT nextval('public.notification_channels_id_seq'::regclass);

ALTER TABLE ONLY public.password_resets ALTER COLUMN id SET DEFAULT nextval('public.password_resets_id_seq'::regclass);

ALTER TABLE ONLY public.port_allocations ALTER COLUMN id SET DEFAULT nextval('public.port_allocations_id_seq'::regclass);

ALTER TABLE ONLY public.schedules ALTER COLUMN id SET DEFAULT nextval('public.schedules_id_seq'::regclass);

ALTER TABLE ONLY public.server_accesses ALTER COLUMN id SET DEFAULT nextval('public.server_accesses_id_seq'::regclass);

ALTER TABLE ONLY public.server_databases ALTER COLUMN id SET DEFAULT nextval('public.server_databases_id_seq'::regclass);

ALTER TABLE ONLY public.server_invites ALTER COLUMN id SET DEFAULT nextval('public.server_invites_id_seq'::regclass);

ALTER TABLE ONLY public.servers ALTER COLUMN id SET DEFAULT nextval('public.servers_id_seq'::regclass);

ALTER TABLE ONLY public.ssh_keys ALTER COLUMN id SET DEFAULT nextval('public.ssh_keys_id_seq'::regclass);

ALTER TABLE ONLY public.template_revisions ALTER COLUMN id SET DEFAULT nextval('public.template_revisions_id_seq'::regclass);

ALTER TABLE ONLY public.templates ALTER COLUMN id SET DEFAULT nextval('public.templates_id_seq'::regclass);

ALTER TABLE ONLY public.users ALTER COLUMN id SET DEFAULT nextval('public.users_id_seq'::regclass);

INSERT INTO public.backups VALUES (1, '2026-12-23 10:32:13.482213+00', NULL, 1, 'backup', 'Succeeded', 0, 0, '', '', '', '', NULL, false, '', NULL, false, '', false, 0, '', false);

INSERT INTO public.clusters VALUES (1, '2026-12-23 10:32:13.470046+00', '2026-12-23 10:32:13.470046+00', 'local', 'local (in-cluster)', true, '', '', '', true, '', 0, NULL, '');

INSERT INTO public.database_hosts VALUES (1, '2026-12-23 10:32:13.483438+00', '2026-12-23 10:32:13.483438+00', 'db', '', '10.0.0.5', 3306, '', 0, 'root', 'enc:eLmBNm4/+5chvIt9JCuzjtqdYKP6KYc4xJ4EEJ3sY6As6w==', '', '', 0, false, 0, '', '', '', false, '', NULL);

INSERT INTO public.port_allocations VALUES (1, 30000, 1, 'p25565');

INSERT INTO public.schedules VALUES (1, '2026-12-23 10:32:13.480774+00', '2026-12-23 10:32:13.480774+00', 1, 'nightly', '', NULL, '', '', true, '', NULL, NULL, '', NULL, 0);

INSERT INTO public.server_databases VALUES (1, '2026-12-23 10:32:13.484683+00', 1, 1, 's1_a', 'u1_a', 'enc:9yghf5qMiU0gcOD7F+Zg/EhNf/RaUika66c+RMVVBdc=', '%');

INSERT INTO public.servers VALUES (1, 'old-one', '2026-12-23 10:32:13.476762+00', '2026-12-23 10:32:13.477944+00', 'Old one', 2, 1, 1, '', NULL, '', 'quetzal-srv-old-one', 1, 'Running', '{}', '{"MOTD":"it''s here"}', 'enc:7wwL4tjIOr7JPqAw4fluauh81bWNHGw5Hxh+T1fcji7I9oqi6q1VgAnJDZZKnA==', '{"type":""}', '[{"name":"game","port":25565,"protocol":"TCP","primary":true}]', '{}', NULL, '{"enabled":false}', NULL, false, 0, false, NULL, NULL, '{"enabled":false,"idleMinutes":0,"wakeOnConnect":false,"proxy":false}', false, NULL, NULL, NULL, '{"phase":"Running"}');

INSERT INTO public.sessions VALUES ('t', 1, '2026-12-23 11:32:13.485863+00', '2026-12-23 10:32:13.485979+00');

INSERT INTO public.settings VALUES ('quota_semantics', '0-is-none');
INSERT INTO public.settings VALUES ('storage_quota', 'existing-unlimited');
INSERT INTO public.settings VALUES ('db_host_address_trust', 'existing-trusted');
INSERT INTO public.settings VALUES ('instance_id', '06bafe4542bed019');

INSERT INTO public.templates VALUES (1, 'game', 'Game', '', '', '', 1, '2026-12-23 10:32:13.475553+00', '2026-12-23 10:32:13.475553+00', '[{"displayName":"","ref":"example.org/game:1","default":true}]', NULL, './run', NULL, '', '', '', 0, NULL, NULL, NULL, NULL, NULL, '{"type":""}', '/data', NULL, '{}');

INSERT INTO public.users VALUES (1, 'admin', 'x', '', false, '', true, NULL, '2026-12-23 10:32:13.472711+00', '2026-12-23 10:32:13.472711+00', 0, 0, 0, 0, '', false, 0, NULL);
INSERT INTO public.users VALUES (2, 'player', 'x', '', false, '', false, NULL, '2026-12-23 10:32:13.474155+00', '2026-12-23 10:32:13.474155+00', 2, 0, 0, 0, '', false, 0, NULL);

SELECT pg_catalog.setval('public.admin_roles_id_seq', 1, false);

SELECT pg_catalog.setval('public.api_keys_id_seq', 1, false);

SELECT pg_catalog.setval('public.audit_entries_id_seq', 1, false);

SELECT pg_catalog.setval('public.backup_configs_id_seq', 1, false);

SELECT pg_catalog.setval('public.backups_id_seq', 1, true);

SELECT pg_catalog.setval('public.clusters_id_seq', 1, true);

SELECT pg_catalog.setval('public.database_hosts_id_seq', 1, true);

SELECT pg_catalog.setval('public.email_confirmations_id_seq', 1, false);

SELECT pg_catalog.setval('public.events_id_seq', 1, false);

SELECT pg_catalog.setval('public.notification_channels_id_seq', 1, false);

SELECT pg_catalog.setval('public.password_resets_id_seq', 1, false);

SELECT pg_catalog.setval('public.port_allocations_id_seq', 1, true);

SELECT pg_catalog.setval('public.schedules_id_seq', 1, true);

SELECT pg_catalog.setval('public.server_accesses_id_seq', 1, false);

SELECT pg_catalog.setval('public.server_databases_id_seq', 1, true);

SELECT pg_catalog.setval('public.server_invites_id_seq', 1, false);

SELECT pg_catalog.setval('public.servers_id_seq', 1, true);

SELECT pg_catalog.setval('public.ssh_keys_id_seq', 1, false);

SELECT pg_catalog.setval('public.template_revisions_id_seq', 1, false);

SELECT pg_catalog.setval('public.templates_id_seq', 1, true);

SELECT pg_catalog.setval('public.users_id_seq', 2, true);

ALTER TABLE ONLY public.admin_roles
    ADD CONSTRAINT admin_roles_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.api_keys
    ADD CONSTRAINT api_keys_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.audit_entries
    ADD CONSTRAINT audit_entries_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.backup_configs
    ADD CONSTRAINT backup_configs_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.backups
    ADD CONSTRAINT backups_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.clusters
    ADD CONSTRAINT clusters_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.database_hosts
    ADD CONSTRAINT database_hosts_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.email_confirmations
    ADD CONSTRAINT email_confirmations_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.events
    ADD CONSTRAINT events_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.file_uploads
    ADD CONSTRAINT file_uploads_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.notification_channels
    ADD CONSTRAINT notification_channels_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.password_resets
    ADD CONSTRAINT password_resets_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.port_allocations
    ADD CONSTRAINT port_allocations_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.rate_counters
    ADD CONSTRAINT rate_counters_pkey PRIMARY KEY (key);

ALTER TABLE ONLY public.schedules
    ADD CONSTRAINT schedules_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.server_accesses
    ADD CONSTRAINT server_accesses_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.server_databases
    ADD CONSTRAINT server_databases_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.server_invites
    ADD CONSTRAINT server_invites_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.server_tombstones
    ADD CONSTRAINT server_tombstones_pkey PRIMARY KEY (namespace);

ALTER TABLE ONLY public.servers
    ADD CONSTRAINT servers_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.sessions
    ADD CONSTRAINT sessions_pkey PRIMARY KEY (token);

ALTER TABLE ONLY public.settings
    ADD CONSTRAINT settings_pkey PRIMARY KEY (key);

ALTER TABLE ONLY public.sftp_cursors
    ADD CONSTRAINT sftp_cursors_pkey PRIMARY KEY (server_id);

ALTER TABLE ONLY public.ssh_keys
    ADD CONSTRAINT ssh_keys_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.template_revisions
    ADD CONSTRAINT template_revisions_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.templates
    ADD CONSTRAINT templates_pkey PRIMARY KEY (id);

ALTER TABLE ONLY public.users
    ADD CONSTRAINT users_pkey PRIMARY KEY (id);

CREATE UNIQUE INDEX idx_access_server_user ON public.server_accesses USING btree (server_id, user_id);

CREATE UNIQUE INDEX idx_admin_roles_name ON public.admin_roles USING btree (name);

CREATE UNIQUE INDEX idx_api_keys_hash ON public.api_keys USING btree (hash);

CREATE INDEX idx_api_keys_user_id ON public.api_keys USING btree (user_id);

CREATE INDEX idx_audit_entries_server_id ON public.audit_entries USING btree (server_id);

CREATE INDEX idx_audit_entries_user_id ON public.audit_entries USING btree (user_id);

CREATE INDEX idx_backups_server_id ON public.backups USING btree (server_id);

CREATE UNIQUE INDEX idx_clusters_slug ON public.clusters USING btree (slug);

CREATE UNIQUE INDEX idx_email_confirmations_token_hash ON public.email_confirmations USING btree (token_hash);

CREATE INDEX idx_email_confirmations_user_id ON public.email_confirmations USING btree (user_id);

CREATE INDEX idx_events_server_id ON public.events USING btree (server_id);

CREATE INDEX idx_events_type ON public.events USING btree (type);

CREATE INDEX idx_file_uploads_expires_at ON public.file_uploads USING btree (expires_at);

CREATE INDEX idx_file_uploads_server_id ON public.file_uploads USING btree (server_id);

CREATE INDEX idx_file_uploads_user_id ON public.file_uploads USING btree (user_id);

CREATE UNIQUE INDEX idx_invite_server_email ON public.server_invites USING btree (server_id, email);

CREATE INDEX idx_notification_channels_server_id ON public.notification_channels USING btree (server_id);

CREATE UNIQUE INDEX idx_password_resets_token_hash ON public.password_resets USING btree (token_hash);

CREATE INDEX idx_password_resets_user_id ON public.password_resets USING btree (user_id);

CREATE UNIQUE INDEX idx_port_allocations_node_port ON public.port_allocations USING btree (node_port);

CREATE INDEX idx_port_allocations_server_id ON public.port_allocations USING btree (server_id);

CREATE INDEX idx_rate_counters_reset_at ON public.rate_counters USING btree (reset_at);

CREATE INDEX idx_schedules_server_id ON public.schedules USING btree (server_id);

CREATE INDEX idx_server_databases_server_id ON public.server_databases USING btree (server_id);

CREATE UNIQUE INDEX idx_server_invites_token_hash ON public.server_invites USING btree (token_hash);

CREATE INDEX idx_servers_cluster_id ON public.servers USING btree (cluster_id);

CREATE UNIQUE INDEX idx_servers_slug ON public.servers USING btree (slug);

CREATE INDEX idx_servers_template_id ON public.servers USING btree (template_id);

CREATE INDEX idx_sessions_user_id ON public.sessions USING btree (user_id);

CREATE UNIQUE INDEX idx_ssh_keys_user_fingerprint ON public.ssh_keys USING btree (user_id, fingerprint);

CREATE INDEX idx_ssh_keys_user_id ON public.ssh_keys USING btree (user_id);

CREATE UNIQUE INDEX idx_template_revision ON public.template_revisions USING btree (template_id, version);

CREATE UNIQUE INDEX idx_templates_slug ON public.templates USING btree (slug);

CREATE INDEX idx_users_admin_role_id ON public.users USING btree (admin_role_id);

CREATE INDEX idx_users_email ON public.users USING btree (email);

CREATE UNIQUE INDEX idx_users_username ON public.users USING btree (username);

