# Changelog

All notable, user-visible changes to this provider are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

History older than 3.39.0 lives in the
[GitHub Releases](https://github.com/aminueza/terraform-provider-minio/releases) pages.

## [Unreleased]

## [3.50.0] - 2026-12-29

### Added

- `minio_service_stop`, `minio_service_freeze`, `minio_service_unfreeze`,
  `minio_config_restore`, and `minio_bucket_metadata_import` actions
  (Terraform 1.14 or later). They run through the existing mux without state,
  check MinIO's admin API before making changes, and accept an optional
  `timeout`. The metadata import action rejects zip entries for a different
  bucket, and service actions report per-node failures
  ([#1545](https://github.com/aminueza/terraform-provider-minio/issues/1545)).

### Fixed

- `minio_config_history` lists the history on community MinIO. Its default
  `limit` of `-1` never reached MinIO, whose route accepts only digits, so the
  data source returned no entries and a warning that config history may be an
  Enterprise-only feature. The default is now `1000000`, `-1` still means
  every entry, and `0` still returns up to 10. A `limit` below `-1` now fails
  at plan time (it never returned entries). The warning now appears only when
  MinIO answers that it does not serve the API. A read now gets
  `request_timeout_seconds` plus 10 seconds instead of 10 seconds, and a read
  that runs out of time gets an error that says so. A history that takes
  MinIO longer than `request_timeout_seconds` to read still fails
  ([#1553](https://github.com/aminueza/terraform-provider-minio/issues/1553)).
- `minio_config_restore` stores the `data` of the restored entry. MinIO
  deletes the entry when it restores it, so `data` was always empty. The
  example now passes `restore_id` as a variable: with
  `entries[0].restore_id`, every apply would restore another entry
  ([#1553](https://github.com/aminueza/terraform-provider-minio/issues/1553)).
- `minio_config_restore` `data` and `minio_config_history` `entries` are
  sensitive. MinIO keeps the raw body of each config change as its history
  entry and decrypts it when it lists the history, so an entry's `data`
  carries the secrets of that change, such as a webhook `auth_token` or a
  database `connection_string`. The whole `entries` list is sensitive,
  because the SDK cannot mark one field of a computed nested list: its
  `restore_id` and `create_time` show as sensitive in plans too, and an
  output that exposes `entries` needs `sensitive = true`.

## [3.49.1] - 2026-12-24

### Fixed

- `minio_s3_bucket_lifecycle` accepts `days = 0` in a `transition` block, which
  makes MinIO transition objects immediately, and `days` or `date` values that
  are only known after apply. The plan failed with "requires either days or
  date" in both cases before.

### Security

- `minio_iam_policy_document` keeps every `condition` block of a statement.
  Each block replaced the previous one, so the `json` output kept only one of
  them, and a policy built from it allowed or denied more than the
  configuration said. Upgrade **and re-apply**: the next plan updates each
  policy built from a statement with more than one `condition` block.

## [3.49.0] - 2026-12-18

### Added

- `minio_iam_idp_tls` resource for the `identity_tls` configuration of the
  X.509 client certificate STS API: `skip_verify` and `comment`, which so far
  could only be set through `minio_config`. MinIO applies the configuration
  after a restart, so `restart_required` stays `true` and the state keeps the
  configured values until the server reports them
  ([#1521](https://github.com/aminueza/terraform-provider-minio/issues/1521)).
- `minio_iam_idp_plugin` resource for the `identity_plugin` configuration
  of the AssumeRoleWithCustomToken STS API: `url`, `auth_token`,
  `role_policy`, `role_id` and `comment`. MinIO redacts `auth_token`, so it
  is sensitive and the state keeps the configured value. Like
  `minio_iam_idp_tls`, the configuration takes effect after a restart
  ([#1521](https://github.com/aminueza/terraform-provider-minio/issues/1521)).
- `minio_lambda_webhook` resource for named `lambda_webhook` targets, the
  S3 Object Lambda functions: `endpoint`, `auth_token`, `client_cert`,
  `client_key`, `comment` and `enable`. It shares the notification targets'
  restart handling: a new or changed target takes effect after a restart, and
  `restart_required` stays `true` until the server reports it. MinIO redacts
  `auth_token`, so the state keeps the configured value
  ([#1521](https://github.com/aminueza/terraform-provider-minio/issues/1521)).
- `minio_server_config_ilm` resource. It sets the `transition_workers` and
  `expiration_workers` of MinIO's `ilm` subsystem, which MinIO applies without
  a restart, as validated numbers instead of strings in `minio_config`. An
  attribute left out of the configuration, or a destroy, puts back the MinIO
  default of 100, and a count changed outside Terraform shows in the next plan
  ([#1521](https://github.com/aminueza/terraform-provider-minio/issues/1521)).
- `minio_server_config_batch` resource. It sets the
  `replication_workers_wait`, `keyrotation_workers_wait` and
  `expiration_workers_wait` of MinIO's `batch` subsystem, the pause a batch
  job takes between objects, which MinIO applies without a restart. Each is a
  duration checked at plan time; a negative or malformed value fails before
  the apply. An attribute left out of the configuration, or a destroy, puts
  back the MinIO default of `0ms`
  ([#1521](https://github.com/aminueza/terraform-provider-minio/issues/1521)).
- `minio_server_config_drive` resource. It sets the `max_timeout` of MinIO's
  `drive` subsystem, the per-call timeout of drive operations, which MinIO
  applies without a restart. MinIO stores a malformed value or a timeout of
  one second or less without an error and then silently uses 30s, so the
  resource rejects those at plan time. Leaving `max_timeout` out, or a
  destroy, puts back the MinIO default of `30s`
  ([#1521](https://github.com/aminueza/terraform-provider-minio/issues/1521)).
- `minio_service_restart` action (Terraform 1.14 or later). It restarts the
  MinIO server and, by default, waits until the admin API answers again,
  reporting each phase as action progress. Use it from `terraform apply
  -invoke` or from an `action_trigger`, for example after creating a
  notification target that only takes effect after a restart. It is the first
  action of the provider, served by the plugin framework half of the existing
  mux next to the SDKv2 resources; `minio_service_action` is unchanged. The
  restart uses MinIO's admin API, so it works against MinIO and RustFS; on
  S3-compatible services without that API (R2, B2, Spaces, Hetzner, Ceph RGW,
  Garage) the action checks first and fails without restarting anything. An
  invalid `timeout` fails at plan time, before an `action_trigger` changes the
  resource it follows
  ([#1523](https://github.com/aminueza/terraform-provider-minio/issues/1523)).
- `minio_s3_abort_incomplete_uploads` action (Terraform 1.14 or later). It
  aborts the incomplete multipart uploads in a bucket, optionally under a key
  prefix, each time it is invoked, without the `triggers` that the
  `minio_s3_incomplete_upload_cleanup` resource needs to run again. It uses
  only standard S3 calls, so it works against any S3-compatible backend
  ([#1523](https://github.com/aminueza/terraform-provider-minio/issues/1523)).
- `minio_pool_rebalance_start` action (Terraform 1.14 or later). It starts a
  rebalance of the server pools and, with `wait_for_completion`, reports the
  progress of each pool until the rebalance completes, failing if a pool fails
  or the rebalance is stopped. Like `minio_service_restart`, it checks for
  MinIO's admin API first and fails without starting anything on backends that
  lack it, and its error on a single-pool deployment says why MinIO refuses
  the rebalance
  ([#1523](https://github.com/aminueza/terraform-provider-minio/issues/1523)).
- Resource identity for `minio_s3_bucket` (`bucket`), `minio_iam_user`
  (`name`), `minio_iam_policy` (`name`), `minio_iam_group` (`name`) and
  `minio_iam_service_account` (`access_key`). With Terraform 1.12 or later an
  `import` block can name the object by that attribute
  (`identity = { name = "alice" }`) instead of the import ID, and Terraform
  keeps the identity in state. Resources already in state get their identity
  on the next refresh, without a plan diff. Import by ID works as before, and
  the IDs do not change
  ([#1522](https://github.com/aminueza/terraform-provider-minio/issues/1522)).
- `minio_pool_decommission_start` action (Terraform 1.14 or later). It starts
  the decommission of a server pool, named as on the `minio server` command
  line, and with `wait_for_completion` reports the objects and bytes moved
  until it completes, failing if the decommission fails or is canceled. Before
  starting, it refuses with an explanation an unknown pool, a single-pool
  deployment, a decommission already running, and the last pool that still
  takes writes, which MinIO would accept and then fail. A decommission cannot
  be undone: once it completes, remove the pool from the command line of
  every server and restart them. Like the other admin actions, it fails
  without starting anything on backends without MinIO's admin API
  ([#1523](https://github.com/aminueza/terraform-provider-minio/issues/1523)).

- List resources (Terraform 1.14 or later) for `minio_s3_bucket`,
  `minio_iam_user`, `minio_iam_group`, `minio_iam_policy` and
  `minio_iam_service_account`. A `list` block in a `.tfquery.hcl` file finds
  the existing objects by their resource identity, and with
  `include_resource = true` `terraform query -generate-config-out` writes the
  configuration and `import` blocks for them. Buckets can be filtered by
  `prefix`; policies leave out MinIO's built-in ones unless `include_builtin`
  is set; service accounts are listed for one `user`. The bucket listing uses
  S3 `ListBuckets` and works on S3-compatible services; the others need
  MinIO's admin API and fail with an error on backends without it
  ([#1523](https://github.com/aminueza/terraform-provider-minio/issues/1523)).

### Fixed

- Destroying `minio_pool_decommission` after its decommission completed no
  longer marks the pool's decommission as canceled. Delete cancelled the
  decommission whatever its state, and MinIO accepts a cancel of a completed
  decommission: the pool then read `canceled` instead of `decommissioned`,
  although its data had already moved off it. Delete now cancels only a
  decommission still in progress
  ([#1535](https://github.com/aminueza/terraform-provider-minio/pull/1535)).

- `minio_batch_job` without `wait_for_status` no longer fails its create, most
  of the time, with "The specified job does not exist". MinIO has no status
  for a job until its worker starts, so the provider now reports a job it just
  submitted as `started`
  ([#1524](https://github.com/aminueza/terraform-provider-minio/issues/1524)).
- `minio_batch_job` now drops a job that no longer exists on the server, for
  example one cancelled with `mc batch cancel`, and plans a new one. Before,
  the refresh and the destroy failed with "The specified job does not exist",
  because the provider checked for an error code MinIO never sends
  (`XMinioBatchJobNotFound` instead of `XMinioAdminNoSuchJob`)
  ([#1524](https://github.com/aminueza/terraform-provider-minio/issues/1524)).
- The `minio_batch_job` example used a YAML layout that MinIO rejects with
  "Invalid arguments specified". It now uses MinIO's batch job format
  ([#1524](https://github.com/aminueza/terraform-provider-minio/issues/1524)).
- `minio_s3_incomplete_upload_cleanup` with `prefix` now aborts the matching
  incomplete uploads on MinIO. MinIO treats the prefix of
  ListMultipartUploads as an exact object name, so a prefix such as `logs/`
  listed nothing and the apply succeeded without removing any upload. The
  provider now lists every incomplete upload in the bucket and matches the
  prefix itself
  ([#1511](https://github.com/aminueza/terraform-provider-minio/issues/1511)).

- `minio_debug` (and `MINIO_DEBUG`) now does what the documentation says: it
  logs the headers of every S3 and admin API request and response at the DEBUG
  level, so they show with `TF_LOG=DEBUG`. Before, the provider accepted the
  argument and ignored it. The log redacts request signatures, session tokens
  and SSE-C keys. Response bodies are logged only for failed requests
  ([#1507](https://github.com/aminueza/terraform-provider-minio/issues/1507)).
- `minio_server_config_api`, `minio_server_config_browser`,
  `minio_server_config_compression`, `minio_server_config_heal`,
  `minio_server_config_region`, `minio_server_config_scanner`,
  `minio_server_config_site` and `minio_server_config_storage_class` now read
  their values when an environment variable of their subsystem is set on the
  server. MinIO then prints a `# MINIO_...=` line before the subsystem's own
  line, and the provider read nothing: a change made outside Terraform never
  showed in the plan, an import stored only the id, and
  `minio_server_config_site` never cleared `restart_required`. An import of
  `minio_config` stored the `# MINIO_...=` line and the subsystem name in
  `value`
  ([#1537](https://github.com/aminueza/terraform-provider-minio/issues/1537)).
- Boolean keys of the compression, policy plugin, LDAP, OpenID, notify and
  audit webhook resources are now read the way MinIO parses them, so `true`,
  `1`, `enabled` and the other spellings MinIO accepts read as on. Before, a
  value other than `on` read as off, so a flag changed outside Terraform to
  `true` planned no change. An empty value keeps the default where MinIO does
  the same, and an unknown value is now an error instead of off
  ([#1538](https://github.com/aminueza/terraform-provider-minio/issues/1538)).

### Security

- Bumped the Go toolchain from go1.26.11 to go1.26.12, which fixes three
  standard library vulnerabilities that the provider's HTTP client calls
  reach: [GO-2026-7049](https://pkg.go.dev/vuln/GO-2026-7049) (an HTTPS proxy
  HTTP/2 connection pooled under the target authority in `net/http`),
  [GO-2026-7051](https://pkg.go.dev/vuln/GO-2026-7051) (excessive CPU
  consumption in IDNA processing in `net/http`) and
  [GO-2026-7052](https://pkg.go.dev/vuln/GO-2026-7052) (excessive CPU usage
  in `ReverseProxy` when forwarding many trailers in `net/http/httputil`).
  Release binaries are built with this toolchain.

## [3.48.2] - 2026-12-09

### Fixed

- `minio_s3_bucket`, `minio_s3_bucket_policy` and
  `minio_s3_bucket_anonymous_access` treat a `200 OK` answer to the bucket
  policy delete as success. Ceph RADOS Gateway answers that request with
  `200 OK` and an empty body where AWS and MinIO answer `204`, and minio-go
  accepts only `204`, so creating a `minio_s3_bucket` with the default
  `acl = "private"` failed with `unable to remove bucket policy: 200 OK` and
  left the bucket tainted
  ([#1503](https://github.com/aminueza/terraform-provider-minio/issues/1503)).

## [3.48.1] - 2026-12-04

### Fixed

- `minio_s3_bucket_cors` removes the bucket's CORS configuration with
  DeleteBucketCors on destroy, instead of writing an empty one. S3-compatible
  backends that answer an empty `CORSConfiguration` with `MalformedXML` failed
  the destroy and kept the old rules on the bucket
  ([#1499](https://github.com/aminueza/terraform-provider-minio/issues/1499)).

## [3.48.0] - 2026-11-27

### Added

- `minio_notify_kafka` and its data source expose `compression_codec`,
  `compression_level` and `batch_commit_timeout`, the Kafka producer
  compression and batch commit keys MinIO added in RELEASE.2023-12-02 and
  RELEASE.2024-09-09. The plan rejects a `batch_commit_timeout` above `0s`
  without `queue_dir` or with a `batch_size` of 1 or less,
  `compression_level` without `compression_codec`, and a gzip
  `compression_level` outside -2..9: an enabled target refuses those
  combinations and a disabled one stores them without ever acting on them.
  ([#1369](https://github.com/aminueza/terraform-provider-minio/issues/1369))
- `minio_audit_webhook` and `minio_logger_webhook` expose MinIO's retry and
  timeout keys `max_retry`, `retry_interval` and `http_timeout`, and
  `minio_audit_webhook` also gains `queue_dir`. Removing one of the retry or
  timeout fields writes MinIO's own default (`0`, `3s` or `5s`) back to the
  server, never an empty value
  ([#1370](https://github.com/aminueza/terraform-provider-minio/issues/1370)).
  Upgrade note: leaving these fields out now means "MinIO's default", not
  "whatever the server has", so a value previously set with
  `mc admin config set` is reset on the first apply; copy it into your
  configuration first. The keys need a MinIO at least as new as the release
  each field's documentation names: older servers glue an unknown key onto
  the value before it and corrupt the target.

### Changed

- `minio_logger_webhook`, `minio_audit_webhook` and `minio_audit_kafka` now
  fail on create when a target with the same name already exists on the
  server, with an error that points at `terraform import`, instead of merging
  into it and taking it over. MinIO applies these three subsystems without a
  restart, so the server's answer is reliable. A create whose write fails
  is saved as tainted, so the retry replaces it instead of failing the check
  on a target the failed write may have saved. The `minio_notify_*` targets
  apply only after a restart and cannot be checked this way; their docs now
  say so
  ([#1438](https://github.com/aminueza/terraform-provider-minio/issues/1438)).

- `minio_s3_bucket_policy` and `minio_s3_bucket_versioning` now read the setting they
  protect (versioning and policy respectively) before writing. Credentials that cannot
  read it, and backends that do not implement those APIs, skip the check with a warning
  and keep working as before; any other read failure aborts the write instead of
  proceeding unprotected.

### Fixed

- `minio_iam_user`, `minio_iam_policy`, `minio_iam_group`, `minio_iam_group_policy`
  and the IAM membership and attachment resources treat RustFS's
  `NoSuchResource` answer as "does not exist", next to MinIO's
  `XMinioAdminNoSuch*` codes. Since 3.47.0 the existence check before create
  failed on RustFS for every new user or policy, and a user, group or policy
  removed outside Terraform failed the refresh instead of leaving the state.
  A bare HTTP 404 is still not taken as "does not exist". RustFS answers a
  missing user and a missing group the same way, so
  `minio_iam_user_group_membership` delete checks the group first and keeps
  removing the user from the other groups, and `minio_iam_group_membership`
  update looks the group up before it treats the answer as a missing user
  ([#1484](https://github.com/aminueza/terraform-provider-minio/issues/1484),
  [#1485](https://github.com/aminueza/terraform-provider-minio/issues/1485)).

- `minio_logger_webhook`, `minio_audit_webhook` and `minio_notify_kafka` now
  refuse `max_retry`, `retry_interval`, `http_timeout` and
  `batch_commit_timeout` on a MinIO server that does not have them, with an
  error naming the first release that does, instead of writing them and
  silently corrupting the value written before them (the endpoint, for
  example). A value equal to the one MinIO seeds (`max_retry=0`,
  `retry_interval=3s`, `http_timeout=5s`, `batch_commit_timeout=0s`) is dropped
  instead, as `publisher_confirms=off` already was, so targets that do not set
  these attributes keep working on old servers, also after a rollback from a
  newer one. A refused update leaves the state unchanged. `http_timeout`
  reaches `minio_audit_webhook` only in
  RELEASE.2024-09-22T00-33-43Z, one release after its help text lists it, so
  on RELEASE.2024-09-13T20-26-02Z the guard cannot catch it
  ([#1462](https://github.com/aminueza/terraform-provider-minio/issues/1462)).
- `data.minio_account_info` no longer fails with `json: cannot unmarshal
  object into Go struct field ... tags` when any bucket in the account carries
  tags. MinIO sends a tagged bucket's tags in a shape madmin cannot decode; the
  provider now rewrites that field, which never holds tag data, before the
  decode
  ([#1460](https://github.com/aminueza/terraform-provider-minio/issues/1460)).
- `minio_s3_object_legal_hold` now logs the server's code and message when a
  read drops it from state. A legal hold on a bucket without object locking is
  dropped for `InvalidRequest: Bucket is missing ObjectLockConfiguration`
  instead of the old, misleading "not found" warning.
  ([#1413](https://github.com/aminueza/terraform-provider-minio/issues/1413))
- `minio_server_config_etcd`: removing `client_cert` or `client_cert_key` from the
  configuration now clears them on the server by sending them as empty `key=`
  values, applied after the usual MinIO restart. MinIO merges `set-config-kv`
  into the subsystem's current settings, so the omitted keys kept their old
  values before and the resource showed a permanent diff that could never be
  resolved. The read now keeps the configured values in state while a restart is
  pending, and `restart_required` returns to `false` once the restart lands; it
  used to stay `true` forever. The read also finds the values now when a
  `MINIO_ETCD_*` environment variable makes `get-config-kv` print a `# ...`
  line first. After upgrading, the first plan may show one
  pending diff if a restart was still pending
  ([#1439](https://github.com/aminueza/terraform-provider-minio/issues/1439)).
- `minio_notify_amqp`: setting `publisher_confirms` against a MinIO server older
  than RELEASE.2021-06-17T00-10-46Z now fails with a clear error naming that
  release, instead of succeeding and silently corrupting the config value
  written before it: MinIO's `set-config-kv` parser glues a key the server does
  not know onto the previous value. Targets that do not set the attribute keep
  working on old servers: the provider drops the explicit `off` it sends before
  writing, because absent and `off` mean the same thing on a server without the
  key. Before sending `publisher_confirms`, the provider asks the server which
  keys `notify_amqp` has (`help-config-kv`), and fails closed: if that call
  fails, the write fails too
  ([#1462](https://github.com/aminueza/terraform-provider-minio/issues/1462)).
- The cross-protection workaround in `minio_s3_bucket_policy` and `minio_s3_bucket_versioning`
  now captures the setting it protects before the write, so a versioning or policy loss
  caused by the write itself can be restored; the snapshot used to be taken after the
  write and could never catch that case. A snapshot read that fails for a reason other
  than missing permission or an unimplemented API now aborts the write instead of
  silently skipping the protection, and a failed restore is reported as an error and
  leaves the resource tainted instead of only being logged. ([#1389](https://github.com/aminueza/terraform-provider-minio/issues/1389))

## [3.47.0] - 2026-11-24

### Added

- `minio_notify_amqp` and its data source expose `publisher_confirms`. With
  it on, MinIO waits for the broker to confirm each published message and
  treats a rejected publish as an error; pair it with `queue_dir` for
  guaranteed delivery
  ([#1371](https://github.com/aminueza/terraform-provider-minio/issues/1371)).
- `minio_server_config_api` exposes the remaining keys of the `api` subsystem as
  optional attributes: `delete_cleanup_interval`, `gzip_objects`,
  `list_quorum`, `object_max_versions`, `odirect`, `replication_max_lrg_workers`,
  `replication_max_workers` and `replication_priority`. Setting
  `odirect = false` also writes `disable_odirect=on`, because MinIO keeps
  O_DIRECT on while that key is unset
  ([#1327](https://github.com/aminueza/terraform-provider-minio/issues/1327)).
- `minio_server_config_policy_plugin`: manages the `policy_plugin` subsystem,
  which routes every authorization decision to an external service such as
  Open Policy Agent. The fields map the subsystem's keys: `url`,
  `auth_token`, `enable_http2` and `comment`
  ([#1326](https://github.com/aminueza/terraform-provider-minio/issues/1326)).
- `minio_server_config_site`: manages the `site` subsystem, MinIO's
  replacement for the legacy `region` subsystem. The fields map the
  subsystem's keys: `name`, `region` and `comment`; when both the site
  region and the legacy `region` subsystem are set, the site region takes
  precedence for the region MinIO reports
  ([#1323](https://github.com/aminueza/terraform-provider-minio/issues/1323)).
- `minio_server_config_browser`: manages the `browser` subsystem, which sets
  the security headers of the embedded console. The fields map the
  subsystem's keys: `csp_policy`, `hsts_seconds`, `hsts_include_subdomains`,
  `hsts_preload` and `referrer_policy`
  ([#1325](https://github.com/aminueza/terraform-provider-minio/issues/1325)).
- `minio_server_config_compression`: manages the `compression` subsystem,
  which controls transparent object compression. The fields map the
  subsystem's keys: `enable`, `extensions`, `mime_types`, `allow_encryption`
  and `comment` ([#1324](https://github.com/aminueza/terraform-provider-minio/issues/1324)).

### Changed

- `minio_notify_webhook`, `minio_notify_nats`, `minio_notify_kafka`,
  `minio_logger_webhook`, `minio_audit_webhook`, `minio_audit_kafka`, and
  `minio_server_config_etcd` now require the private key path (`client_key`,
  `client_tls_key`, `client_cert_key`) whenever the matching certificate path
  is set: MinIO only accepts the pair together, and a certificate-only
  configuration would plan to clear the key the server holds. Configurations
  that manage an imported target holding both and declare only the certificate
  now fail at plan time, so declare the key path next to the certificate
  ([#1355](https://github.com/aminueza/terraform-provider-minio/issues/1355)).
- `minio_iam_group`, `minio_iam_policy`, `minio_iam_group_policy`, and
  `minio_s3_bucket` now fail to create when an object with that name already
  exists instead of taking over or overwriting the existing object. Import
  existing objects with `terraform import` (or an `import` block) to manage
  them. Create now looks up IAM groups and policies first, so provider
  credentials must also allow reading them (`GetGroupDescription`,
  `InfoCannedPolicy`). `minio_iam_group` must be referenced by attribute from
  membership resources (`minio_iam_group_membership`,
  `minio_iam_group_user_attachment`, `minio_iam_user_group_membership`): a
  membership resource with a literal group name that applies first creates the
  group implicitly, and the group resource then fails to create
  ([#1393](https://github.com/aminueza/terraform-provider-minio/issues/1393)).
- `minio_notify_kafka`, `minio_audit_kafka`, and `data.minio_notify_kafka` now
  expose `sasl` as a boolean defaulting to `false`, sent to MinIO as
  `sasl=on`/`sasl=off`. Configurations that set `sasl_username` or
  `sasl_password` without `sasl = true` now fail at plan time instead of the
  credentials being silently ignored by MinIO, so add `sasl = true` where SASL
  authentication is intended. Setups that worked around the missing attribute
  by setting `sasl=on` outside Terraform will now see their plan fail until
  `sasl = true` is added
  ([#1358](https://github.com/aminueza/terraform-provider-minio/issues/1358)).
- `minio_iam_user_policy_attachment`, `minio_iam_group_policy_attachment` and
  `minio_iam_group_user_attachment` now store their import format as `id`
  (`<user_name>/<policy_name>`, `<group_name>/<policy_name>` and
  `<group_name>/<user_name>`) instead of a random `id.PrefixedUniqueId`, so
  stored IDs can be fed directly back into `terraform import` and `import`
  blocks. Existing states migrate to the new ID in place on the next refresh
  with an empty plan and no replacement. The attachment's own plan stays empty,
  but anything that reads the attachment's `.id` (outputs, `null_resource`
  triggers, tags built from it) will see the new value after the first refresh
  ([#1359](https://github.com/aminueza/terraform-provider-minio/issues/1359)).
- `minio_iam_group_policy` now validates `group` against the static group name
  pattern only (LDAP Distinguished Names, which can contain `:`, are rejected
  at plan time) and actually attaches its canned policy to `group` on create
  and detaches it before deleting the policy. Existing configurations whose
  `group` contained `:` must update `group`, and configurations that relied on
  `minio_iam_group_policy` only to create an unattached canned policy must
  migrate to `minio_iam_policy`. On the first refresh after upgrading, a
  previously unattached `minio_iam_group_policy` is dropped from state so the
  next apply recreates it attached, unless its name was generated by the
  provider (`name_prefix` or no `name`): dropping a generated-name resource
  would leak the canned policy, so it stays in state with a warning to run
  `terraform apply -replace` to reattach. Setups that combined
  `minio_iam_group_policy` with `minio_iam_group_policy_attachment` to attach
  the same policy should remove the attachment from the configuration and from
  state (`terraform state rm` or a `removed` block) instead of destroying it,
  because destroying the attachment detaches the policy that
  `minio_iam_group_policy` now manages
  ([#1386](https://github.com/aminueza/terraform-provider-minio/issues/1386)).
- `minio_s3_bucket`: `object_locking` changes on an existing bucket (`false` to
  `true` or `true` to `false`) are now rejected during plan instead of being
  silently ignored in `Update` or forcing destructive replacement via
  `ForceNew`. Because `Read` now refreshes `object_locking` from the server
  instead of keeping stale state, states that previously recorded
  `object_locking = true` on a bucket created without Object Lock will refresh
  to `object_locking = false` and fail to plan until the configuration sets
  `object_locking = false` (matching the live bucket) or the bucket is
  recreated with `object_locking = true`
  ([#1387](https://github.com/aminueza/terraform-provider-minio/issues/1387)).
- `minio_iam_ldap_user_policy_attachment` and
  `minio_iam_ldap_group_policy_attachment`: resource `id` now stores
  `<dn>/<policy>` instead of `<policy>/<dn>` to match their documented import
  format. Existing states migrate to the new ID on the next refresh with an
  empty plan and no replacement
  ([#1354](https://github.com/aminueza/terraform-provider-minio/issues/1354)).
- `minio_iam_users` data source now returns `users` sorted by `name` and
  derives a deterministic `id` from `status` and `name_prefix` instead of
  generating a new Unix timestamp on every read
  ([#1367](https://github.com/aminueza/terraform-provider-minio/issues/1367)).
- `minio_iam_group_membership`: `id` now stores the `group` name instead of
  the Terraform-only `name` label, and `name` is no longer `ForceNew`. Existing
  states created before this change migrate `id` from `name` to `group` on the
  next refresh with an empty plan and no replacement
  ([#1373](https://github.com/aminueza/terraform-provider-minio/issues/1373)).
- `minio_s3_object` now sets `id` to `<bucket_name>/<object_name>` (matching its
  import format) instead of `<object_name>` alone, so stored IDs can be
  imported directly and no longer collide across buckets. Existing states
  migrate on the next refresh without replacement
  ([#1368](https://github.com/aminueza/terraform-provider-minio/issues/1368)).
- `minio_iam_group_user_attachment`: `group_name` now uses
  `validateMinioIamGroupName` instead of the policy name validator, allowing
  group names longer than 96 characters while rejecting `:` and `/` to match
  `minio_iam_group`. Configurations attaching users to groups created outside
  Terraform whose names contain `:` or `/` are rejected at plan time
  ([#1392](https://github.com/aminueza/terraform-provider-minio/issues/1392)).
- `minio_s3_bucket_replication`: `rule` is now required with at least one
  block, so configurations with no `rule` blocks are rejected at plan time
  (`Insufficient rule blocks`) instead of applying with an empty replication
  configuration; remove the resource or keep at least one rule. This is a
  breaking change for configurations that had no `rule` blocks
  ([#1380](https://github.com/aminueza/terraform-provider-minio/issues/1380)).

### Fixed

- `minio_notify_webhook`, `minio_logger_webhook`, `minio_notify_nats`,
  `minio_notify_kafka`, `minio_audit_kafka`, `minio_audit_webhook`,
  `minio_server_config_etcd`, and the `minio_notify_webhook`,
  `minio_notify_kafka`, and `minio_notify_nats` data sources now read
  `client_key`, `client_tls_key`, and `client_cert_key` back from MinIO when
  the server returns them, populating them on `terraform import` and detecting
  out-of-band key path drift while keeping those attributes sensitive
  ([#1355](https://github.com/aminueza/terraform-provider-minio/issues/1355)).
- `minio_s3_bucket_replication` no longer crashes the provider when a rule
  carries an invalid `health_check_period` or `bandwidth_limt`: both fields
  are now validated at plan time, the duration check uses Go duration syntax
  instead of a regex that accepted values like `5|`, and invalid values found
  in state are reported as diagnostics instead of panicking refresh or
  destroy
  ([#1372](https://github.com/aminueza/terraform-provider-minio/issues/1372)).
- `minio_s3_bucket_replication` warns once, not twice, when a target sets
  `secure = false`. The schema validation and the configuration parsing each
  emitted the same unsafe-HTTP warning
  ([#1398](https://github.com/aminueza/terraform-provider-minio/pull/1398)).
- `minio_audit_webhook` refresh now treats the server's "there is no target"
  answer as the target having been removed outside Terraform, dropping the
  resource from state instead of failing the refresh.
- Removing optional notification fields now clears them on the server:
  `minio_notify_webhook`, `minio_logger_webhook`, `minio_notify_nats`,
  `minio_notify_kafka`, `minio_audit_kafka`, `minio_notify_mqtt`,
  `minio_notify_elasticsearch`, `minio_notify_redis` and `minio_notify_amqp`
  send explicit empty values for removed credentials, certificates and plain
  options instead of leaving the old server value in place; removing the
  readable half of a certificate or credential pair also clears the paired
  secret, including after import when the secret is not in state; and values
  cleared outside Terraform are now picked up by refresh
  ([#1353](https://github.com/aminueza/terraform-provider-minio/issues/1353)).
- `minio_iam_group_policy` now attaches the created canned policy to `group`,
  detaches it on delete without disturbing other policies attached to the
  group, drops state when the policy is detached outside Terraform so the next
  plan shows a create, rejects malformed import IDs such as `"developer"` with
  `unexpected format of ID ("developer"), expected <group-name>:<policy-name>`
  instead of panicking, and documents the `<group-name>:<policy-name>` import
  format ([#1386](https://github.com/aminueza/terraform-provider-minio/issues/1386)).
- `minio_s3_bucket`: `Read` (and therefore `terraform import`) now refreshes
  `object_locking` via `GetObjectLockConfig` instead of silently leaving stale
  state or swallowing non-not-found errors during import, and removes the
  stale claim that Object Lock can be added to existing buckets on
  `RELEASE.2025-05-20T20-30-00Z+`
  ([#1387](https://github.com/aminueza/terraform-provider-minio/issues/1387)).
- `minio_iam_ldap_user_policy_attachment` and
  `minio_iam_ldap_group_policy_attachment`: importer format errors now name
  `<dn>/<policy-name>`, IDs still in the old `<policy>/<dn>` order are
  rejected with that message instead of importing into a resource that Read
  immediately drops, and the LDAP group read error no longer mentions a user
  ([#1354](https://github.com/aminueza/terraform-provider-minio/issues/1354)).
- `minio_iam_users` data source now populates `policy_names` and
  `member_of_groups` from `ListUsers`, and documents that service accounts
  are omitted and LDAP policy-mapped users appear under their DN
  ([#1367](https://github.com/aminueza/terraform-provider-minio/issues/1367)).
- `data.minio_s3_object` now formats `last_modified` and non-zero `expires` as
  RFC 3339 strings instead of passing `time.Time` values into string schema
  attributes (which dropped both fields and panicked under `TF_ACC`), and
  returns `d.Set` errors through `NewResourceError`
  ([#1356](https://github.com/aminueza/terraform-provider-minio/issues/1356)).
- `minio_iam_group_membership`: `terraform import` (by `group` name) now
  populates state instead of querying an empty group name, fails cleanly when
  the group does not exist, and lets the first apply after import set `name`
  in state in place without recreating the membership
  ([#1373](https://github.com/aminueza/terraform-provider-minio/issues/1373)).
- `minio_s3_bucket_replication` Read and delete treat `NoSuchBucket` as
  already removed, so deleting the source bucket outside Terraform plans a
  recreation instead of failing every plan and destroy, and
  `minioPutBucketReplication` returns an error if called with no rules
  ([#1380](https://github.com/aminueza/terraform-provider-minio/issues/1380)).
- `minio_iam_policy` and `minio_iam_group_policy` now mark `name_prefix` as
  `Computed` and recover it from generated policy names ending with Terraform's
  26-character unique ID suffix on read/import (`""` for plain `name`
  policies), so importing either resource preserves `name_prefix` without
  forcing replacement on the next plan
  ([#1384](https://github.com/aminueza/terraform-provider-minio/issues/1384)).
- `minio_iam_group_user_attachment`, `minio_iam_group_policy_attachment` and
  `minio_iam_user_group_membership` drop the attachment or membership from state
  when their group or user is deleted outside Terraform
  ([#1377](https://github.com/aminueza/terraform-provider-minio/issues/1377)).
- `minio_s3_object_legal_hold` and `minio_s3_object_retention` now import
  objects whose key contains `#`: the stored ID keeps the key intact by ending
  with `#` when there is no version, `minio_s3_object_legal_hold` reads an
  object that never had a legal hold as `status = "OFF"` instead of failing,
  `minio_s3_object_retention` drops the resource for a deleted version or
  bucket as the legal hold resource already did, and an import ID with no key
  is rejected before any API call
  ([#1378](https://github.com/aminueza/terraform-provider-minio/issues/1378)).
- `minio_iam_policy`, `minio_iam_group_policy`, and the policy attachment
  resources (`minio_iam_group_policy_attachment`,
  `minio_iam_user_policy_attachment`, `minio_iam_ldap_group_policy_attachment`,
  `minio_iam_ldap_user_policy_attachment`) now accept policy names up to 255
  characters and reject commas, while `name_prefix` allows up to 229 characters
  (255 minus the 26-character generated suffix)
  ([#1392](https://github.com/aminueza/terraform-provider-minio/issues/1392)).
- `minio_prometheus_bearer_token` validates `limit` (1 to 2562047 hours) and
  `expires_in` (a whole number of hours above zero) at plan time, instead of
  wrapping into a token that is already expired or failing at apply. Read now
  plans a new token once `token_expiry` has passed, and the docs say that a
  new token or a destroy does not revoke the old one
  ([#1388](https://github.com/aminueza/terraform-provider-minio/issues/1388)).
- `minio_iam_group_membership` no longer deletes the group when removed with no
  users in state, and `userToADD`/`userToRemove` return group lookup errors
  instead of panicking
  ([#1376](https://github.com/aminueza/terraform-provider-minio/issues/1376)).
- `minio_iam_user` now fails to create when a user with that name already exists,
  instead of replacing its secret and status. Import the existing user with
  `terraform import` (or an `import` block) to manage it. Create now reads the
  user first, so the provider credential must also be allowed to read user info
  (`admin:GetUser`).
- `minio_s3_bucket_object_lock_configuration` now requires `days` or `years` on
  `rule.default_retention` at plan time (`ExactlyOneOf`), and both
  `minio_s3_bucket_object_lock_configuration` and `minio_s3_bucket_retention`
  check object lock before versioning so buckets created without object lock
  report the object lock error directly instead of asking for versioning first
  ([#1391](https://github.com/aminueza/terraform-provider-minio/issues/1391)).
- The `minio_s3_bucket_quota`, `minio_s3_bucket_policy`,
  `minio_s3_bucket_tags`, `minio_s3_bucket_cors_config`,
  `minio_s3_bucket_replication`, `minio_s3_bucket_replication_status`,
  `minio_s3_bucket_replication_metrics`, `minio_s3_bucket_notification_config`,
  `minio_iam_groups` and `minio_iam_user_policies` data sources return API
  errors instead of empty or zero values, so a missing bucket, a server that is
  down or missing permissions fail the read. A bucket with nothing configured
  still reads as empty, and a backend without the feature under
  `s3_compat_mode` gives a warning
  ([#1375](https://github.com/aminueza/terraform-provider-minio/issues/1375)).
- `minio_iam_group` no longer attaches the built-in `readonly` policy during
  delete. Check groups whose destroy failed before this fix with
  `mc admin group info` and detach `readonly` if it was not intentionally
  assigned
  ([#1385](https://github.com/aminueza/terraform-provider-minio/issues/1385)).
- `minio_iam_ldap_user_policy_attachment` and
  `minio_iam_ldap_group_policy_attachment` read the policies of their own
  user or group. They used to check whether any LDAP user or group had the
  policy, so a policy detached outside Terraform stayed in the state as long
  as some other entity still had it, and the next apply did not attach it
  again.
- Removing `auth_token`, `client_cert` or `client_key` from a
  `minio_audit_webhook` clears it on the server. MinIO merges a config update
  into the target's current settings, so the old value stayed: audit events
  kept going out with the old token or certificate, and a removed
  `client_cert` came back on every plan. Removing `client_cert` also clears a
  `client_key` that is not in the configuration, such as an imported one,
  since MinIO only accepts the two as a pair. Read also picks up a client
  certificate cleared outside Terraform.
- `minio_notify_amqp` and `minio_notify_elasticsearch` read `url` back from
  the server, and `minio_notify_postgres` reads `connection_string`, so a
  change made outside Terraform shows up in the plan and the next apply puts
  the configured value back. The matching data sources now return these
  values too, so they are stored in the state in clear text (they stay
  marked sensitive, which only hides them in the CLI output). A target
  whose stored value already differs from the configuration shows one diff
  on the first plan after upgrading
  ([#1328](https://github.com/aminueza/terraform-provider-minio/issues/1328)).
- `minio_iam_idp_ldap` sends `lookup_bind_dn`, `user_dn_search_base_dn`,
  `user_dn_search_filter`, `group_search_base_dn` and `group_search_filter`
  empty when they are removed from the configuration. The provider skipped
  empty values and MinIO keeps a key a write leaves out, so the old value
  stayed on the server and the read loaded it back into state. With LDAP
  enabled, MinIO accepts removing the two group search keys together; it
  rejects removing the bind DN, a user search key or one group key alone,
  so that apply now fails with MinIO's error instead of doing nothing. With
  `enable = false` every one of them can be removed. `lookup_bind_password`
  is still sent only when set, because the server never returns it
  ([#1348](https://github.com/aminueza/terraform-provider-minio/issues/1348)).
- `minio_iam_idp_ldap` keeps its planned values in state while MinIO needs a
  restart to apply a change. The read right after a write loaded the
  pre-restart config back, so `server_addr` ended up empty in the state and
  `server_insecure`, `tls_skip_verify` and `starttls` false, while `enable`
  was not affected, and the plan that followed a successful apply showed
  the same change again. `restart_required` now clears on its own once the
  server reports the configured values
  ([#1318](https://github.com/aminueza/terraform-provider-minio/issues/1318)).
- `minio_s3_bucket` reads the bucket quota back from the server, so a quota
  changed or cleared outside Terraform shows up in the plan and the next
  apply puts the configured value back. A bucket whose quota is managed by
  `minio_s3_bucket_quota` shows no diff
  ([#1334](https://github.com/aminueza/terraform-provider-minio/issues/1334)).
- `minio_s3_bucket` reads the bucket policy back and derives `acl` from it,
  so removing or changing the policy outside Terraform shows up in the plan
  and the next apply puts the configured ACL back. A bucket whose `acl` is
  `private` leaves the bucket policy to the resources that manage it
  (`minio_s3_bucket_policy`, `minio_s3_bucket_anonymous_access`), so a public
  policy added outside Terraform to such a bucket is not detected. A public
  `acl` whose policy was replaced by a custom `minio_s3_bucket_policy` keeps
  that policy, because the read cannot tell it apart from one another resource
  manages. Credentials without `s3:GetBucketPolicy` keep refreshing: the read
  keeps `acl` as it is and logs a warning. When upgrading, check for a
  non-private `acl` paired with another resource that writes a different canned
  shape (for example `acl = "public"` plus `minio_s3_bucket_anonymous_access`
  with `access_type = "public-read"`): the two now rewrite each other's policy
  on every apply, where the previous read left it silently in place. The fix is
  to drop `acl` from the bucket
  ([#1333](https://github.com/aminueza/terraform-provider-minio/issues/1333)).
- `minio_s3_bucket_anonymous_access` with `access_type` now shows a diff when
  the bucket policy is removed outside Terraform, or replaced with one that
  matches no canned shape. The read kept the state's `access_type` when the
  server's policy no longer matched it, so the plan stayed empty and the next
  apply never restored the anonymous access. The read now drops `access_type` in
  that case, so the drift shows up in the plan and the next apply puts the
  configured access back
  ([#1332](https://github.com/aminueza/terraform-provider-minio/issues/1332)).
- `minio_s3_object` detects the object being overwritten outside Terraform.
  The configured `content`, `content_base64` or `source` is MD5-hashed at plan
  time and compared against the stored `etag`, so overwriting the object shows
  a diff and the next apply re-uploads the configured content. An overwrite
  whose ETag is not a bare MD5 (a multipart or streamed upload) is not detected
  ([#1330](https://github.com/aminueza/terraform-provider-minio/issues/1330)).
- `minio_iam_user` reads `disable_user` from the server, so enabling or
  disabling a user outside Terraform (for example with
  `mc admin user enable`/`disable`) shows up in the plan and the next apply
  restores the configured value. The read only wrote the server status to the
  computed `status` and never touched `disable_user`, so the change was
  silently carried in state with no diff. A user whose status already drifted
  shows one `disable_user` diff on the first plan after upgrading, and the
  next apply restores the configured status
  ([#1329](https://github.com/aminueza/terraform-provider-minio/issues/1329)).
- `minio_audit_kafka` with `tls = false` or `tls_skip_verify = false`
  writes `tls=off` / `tls_skip_verify=off` on the server. The provider only
  wrote the two fields when they were true, so turning them off sent nothing
  and the server kept its old `on` value
  ([#1331](https://github.com/aminueza/terraform-provider-minio/issues/1331)).
- `minio_server_config_scanner` stores `excess_versions` and `excess_folders`
  as `alert_excess_versions` and `alert_excess_folders`. MinIO's `scanner`
  subsystem has no `excess_*` keys and glued the unknown key onto the value
  written before it, which corrupted `cycle` and left the configured
  thresholds at the server defaults. The Terraform attributes keep their
  names. The old provider's unknown excess keys were glued onto the value
  written before them, usually `cycle`, so a scanner configuration an older
  provider wrote shows one diff on that attribute, and the next apply
  rewrites it
  ([#1322](https://github.com/aminueza/terraform-provider-minio/issues/1322)).
- `minio_logger_webhook` and `minio_audit_kafka` no longer corrupt their
  configuration when `queue_limit` is set. Those MinIO subsystems size their
  queue with `queue_size` and have no `queue_limit` key, and MinIO glued the
  unknown key onto the value written before it, so the `comment`, `queue_dir`
  or the Kafka `topic` was stored with ` queue_limit=N` appended. Both
  resources now have a `queue_size` attribute; `queue_limit` is deprecated
  and sent as `queue_size` when `queue_size` is not set, and the two cannot
  be set together. A target an older provider wrote with `queue_limit` shows
  one `queue_limit` diff (the server still holds the default queue size), and
  the next apply writes every key again, which also repairs the value
  `queue_limit` was glued onto.
- `minio_notify_nats` no longer sends `user_credentials`. MinIO's
  `notify_nats` has no such key and glued it onto the value written before
  it, which corrupted the `subject`, the password or the token. The
  attribute is deprecated and ignored; use `username` and `password`, or
  `token`.
- `minio_notify_mysql` writes the connection string to the server. The
  provider sent it as `connection_string`, a key `notify_mysql` does not have,
  so MinIO dropped it and every MySQL target was stored without a DSN. It is
  now written and read as `dsn_string`, the key MinIO uses. Existing MySQL
  targets show one `connection_string` diff, and the next apply stores the DSN.
- The `minio_notify_*` data sources keep the `Sensitive` flag of the
  resource attributes they copy, so a secret the server returns in clear,
  such as the MySQL DSN with its password, is hidden in plan output. An
  `output` that references one of those attributes now needs
  `sensitive = true`.
- `minio_notify_kafka`, `minio_notify_mqtt` and `minio_notify_nats` no longer
  show a permanent diff for a value MinIO fills in on its own:
  `sasl_mechanism` (kafka), `keep_alive_interval` and `reconnect_interval`
  (mqtt), and `ping_interval` (nats). After a restart the server returns its
  default for these fields even when the configuration doesn't set them, and
  every plan proposed to remove it. They now accept the server's value when
  the configuration leaves them out
  ([#1307](https://github.com/aminueza/terraform-provider-minio/issues/1307)).
- `minio_audit_webhook` reads `enable` from the server, so turning the webhook
  on or off outside Terraform shows up in the plan and the next apply puts the
  configured value back. Import now sets `enable` too. A webhook that an older
  provider wrote as enabled while the configuration says `enable = false`
  shows one `enable` diff, and the next apply disables it
  ([#1317](https://github.com/aminueza/terraform-provider-minio/issues/1317)).
- `minio_ilm_tier` no longer drops a tier from state right after it was
  created. The tier list appears to lag behind `AddTier`, so the read after
  create missed the new tier and the apply failed with "Provider produced
  inconsistent result after apply". The read right after create now polls for
  the tier instead of treating it as removed
  ([#1309](https://github.com/aminueza/terraform-provider-minio/issues/1309)).
- `minio_iam_idp_ldap`, `minio_iam_idp_openid` and `minio_audit_webhook` with
  `enable = false` are written as `enable=off` on the server. The field was
  read from the configuration through a helper that treated `false` as unset
  and substituted the default `true`, so the server kept them enabled
  ([#1305](https://github.com/aminueza/terraform-provider-minio/issues/1305)).
- A `minio_notify_*`, `minio_logger_webhook` or `minio_audit_kafka` target that
  was deleted outside Terraform (for example with `mc admin config reset`) is
  removed from the state and recreated by the next apply. The read treated the
  `there is no target` answer as a restart still pending, so the plan never
  noticed the target was gone. Now that answer is only kept while
  `restart_required` says the server has not applied this target's config yet
  ([#1306](https://github.com/aminueza/terraform-provider-minio/issues/1306)).

- A `minio_notify_*`, `minio_logger_webhook` or `minio_audit_kafka` target keeps
  its planned values in state while MinIO needs a restart to apply a change.
  The read right after a write loaded the pre-restart config back, so the plan
  that followed a successful apply showed the same change again.
  `restart_required` now clears on its own once the server reports the new
  values. A target with `enable = false` is also written as `enable=off`; it
  used to be written enabled, so state and server never agreed after a
  restart. Such existing targets show one `enable` diff and get corrected on
  the next apply. The `minio_notify_*` data sources now report `enable` too,
  instead of leaving it empty.
- Config values containing backslashes, for example a Windows path like
  `C:\path to\dir`, are stored as written instead of with doubled
  backslashes, so the plan stops showing the same change over and over.
  Values MinIO cannot represent, one starting or ending with a double
  or single quote, containing a double quote together with whitespace,
  or containing a line break, are rejected at plan time with a clear error
  instead of never converging. That rejection also applies when the
  field is a secret that MinIO never returns (auth_token,
  client_secret, lookup_bind_password, client_key), where the old
  config applied cleanly but kept a mangled value on the server.
  Affected resources are `minio_notify_*`, `minio_logger_webhook`,
  `minio_audit_kafka`, `minio_audit_webhook`, `minio_iam_idp_ldap`,
  `minio_iam_idp_openid`, `minio_server_config_region` and
  `minio_server_config_etcd`
  ([#1300](https://github.com/aminueza/terraform-provider-minio/issues/1300)).

### Removed

- `minio_s3_incomplete_upload_cleanup` no longer advertises Terraform import,
  because it is a stateless cleanup action whose `triggers` map is not stored
  by MinIO; importing could re-run cleanup on Update or plan changes on the
  next apply. Use `moved` blocks or `terraform state mv` to move existing
  resources between configurations
  ([#1408](https://github.com/aminueza/terraform-provider-minio/issues/1408)).
- `minio_service_action` and `minio_prometheus_bearer_token` no longer
  advertise Terraform import, because MinIO stores neither past service
  actions nor locally signed Prometheus bearer tokens. Importing either
  resource forced replacement on the next plan (`minio_service_action`) or
  re-ran the action on the next apply; use `moved` blocks or `terraform state mv`
  to move existing resources between configurations
  ([#1379](https://github.com/aminueza/terraform-provider-minio/issues/1379)).
- `minio_bucket_metadata_import` no longer advertises Terraform import, because
  every import failed with `Bucket name cannot be empty` and MinIO does not
  retain the applied metadata zip. Applying the resource sends the zip again
  ([#1374](https://github.com/aminueza/terraform-provider-minio/issues/1374)).

## [3.46.4] - 2026-11-17

### Fixed

- Config values that MinIO prints in double quotes because they contain a
  space, such as `comment = "primary webhook"`, are read back whole. The
  `minio_notify_*`, `minio_audit_webhook`, `minio_iam_idp_ldap` and
  `minio_server_config_*` resources stored only `"primary` and showed the
  same change on every plan.
- Removing `comment` or `queue_dir` from a `minio_notify_*` resource clears it
  on the server. MinIO merges a config update into the target's current
  settings, so the old value stayed and every plan showed the removal again.
  Read also picks up a comment or queue directory cleared outside Terraform.
- `minio_s3_bucket_object_lock_configuration` clears `rule` from the state when
  the bucket's default retention was removed outside Terraform. The old rule
  stayed in the state, so the plan showed no change and the retention was never
  put back.
- The `minio_ilm_policy` data source reports errors from reading the bucket
  lifecycle (missing bucket, permissions, server error) instead of returning an
  empty `rules` list, which read as "this bucket has no lifecycle rules". A
  bucket without lifecycle rules still reads as empty. A key without
  `s3:GetLifecycleConfiguration` now fails the read. With `s3_compat_mode`, a
  backend that does not implement bucket lifecycle gives a warning.
  ([#1282](https://github.com/aminueza/terraform-provider-minio/issues/1282)).
- `minio_ilm_policy` removes the bucket's lifecycle configuration when an
  update leaves only abort-only rules (`abort_incomplete_multipart_upload`
  without another action). The old rules, for example an `expiration`, stayed
  on the bucket and every plan showed the same change again
  ([#1286](https://github.com/aminueza/terraform-provider-minio/issues/1286)).

### Security

- Bumped the Go toolchain from go1.26.10 to go1.26.11, which fixes
  [GO-2026-6859](https://pkg.go.dev/vuln/GO-2026-6859): an HTTP/1 server
  using `MaxBytesReader` could crash on a header race in `net/http`. The
  provider only makes HTTP client calls, so it was not exposed, but release
  binaries are built with this toolchain and the security scan blocks every
  pull request until it moves.

## [3.46.3] - 2026-11-10

### Fixed

- `minio_s3_bucket_server_side_encryption` reports errors from reading the
  bucket encryption (network, permissions, server error) instead of dropping
  the resource from state, which made the next plan write the configuration
  again. It is still removed from state when the encryption configuration or
  the bucket was deleted outside Terraform, and destroying it no longer fails
  in that case.
- `minio_s3_bucket_server_side_encryption` no longer shows a diff on every
  plan when `encryption_type = "AES256"` and `kms_key_id` is set. The key is
  ignored for SSE-S3 and MinIO does not return it, so Read always stored an
  empty value.
- The `minio_s3_bucket_encryption` data source reports errors from reading
  the bucket encryption (missing bucket, permissions, server error) instead of
  returning an empty `encryption_type`, which read as "this bucket is not
  encrypted". A bucket without default encryption still reads as empty. A key
  without `s3:GetEncryptionConfiguration` now fails the read. With
  `s3_compat_mode`, a backend that does not implement bucket encryption gives a
  warning.
- `minio_ilm_policy` reports errors from reading the lifecycle configuration
  (network, permissions, server error) instead of dropping the policy from
  state, which made the next plan write it again. It is still removed from
  state when the lifecycle configuration or the bucket was deleted outside
  Terraform, and destroying it no longer fails when the bucket is gone.
- `minio_s3_object_retention.retain_until_date` and `minio_s3_object.expires`
  no longer show a diff on every plan when the timestamp is written with an
  offset other than UTC (for example `2030-01-01T00:00:00-03:00`). MinIO
  returns both in UTC, so the values are now compared as instants.
- `minio_iam_group_policy` reports errors from reading the canned policy
  (network, permissions, server error) instead of dropping it from state, and
  destroy reports them instead of succeeding without deleting the policy. It
  is still removed from state when the policy was deleted outside Terraform.
- `minio_ilm_policy` reports errors from updating its rules, such as a denied
  lifecycle write. Update ignored them, so the apply succeeded, and the next
  plan showed the same change again or planned to create the policy.

## [3.46.2] - 2026-11-07

### Fixed

- `minio_s3_object_tags` is removed from state when its object or bucket was
  deleted outside Terraform, and destroying it no longer fails in that case.
  Every plan used to fail with `NoSuchKey` or `NoSuchBucket` until the
  resource was removed from state by hand.
- `minio_kms_key` no longer drops the key from state when reading its status
  fails (network, permissions, server error); the error is reported instead.
  A key deleted outside Terraform is now detected and removed from state,
  where it used to fail every plan with an encryption error.

## [3.46.1] - 2026-11-07

### Fixed

- `minio_s3_bucket_replication` now rejects two rules on the same
  `target.host`, whatever their target bucket, before it creates any remote
  target ([#1258](https://github.com/aminueza/terraform-provider-minio/issues/1258)).
  MinIO allows only one remote target per endpoint for a bucket, so this
  configuration used to fail with `BucketRemoteAlreadyExists` after the first
  remote target was already created.
- `minio_s3_bucket_replication` reports a failed removal of unused remote
  targets as a warning and keeps the resource in state
  ([#1260](https://github.com/aminueza/terraform-provider-minio/issues/1260)).
  The replication configuration is already written at that point, so the next
  plan used to propose creating it again. Read already ignores remote targets
  no rule uses.
- `minio_s3_bucket_replication` can change a rule's `target.bucket` or
  `target.path` while it keeps its `target.host`
  ([#1257](https://github.com/aminueza/terraform-provider-minio/issues/1257)).
  The provider now drops the rule from the configuration and removes the old
  remote target before it creates the new one; this used to fail with
  `BucketRemoteAlreadyExists`. Toggling `target.synchronous` now updates the
  remote target in place, where it used to be ignored or fail the same way. If
  creating the new remote target fails, the error says that replication to
  that host is stopped until an apply succeeds.

## [3.46.0] - 2026-11-03

### Added

- `minio_ilm_policy`: new `all_versions_expiration` block (`days`,
  `delete_marker`) mapping the MinIO AIStor `AllVersionsExpiration` lifecycle
  action. With `delete_marker = true` it purges objects whose latest version is
  a delete marker, delete marker included. MinIO community servers reject this
  action.

### Fixed

- `minio_s3_bucket_replication` no longer pairs a rule with the remote target
  of the rule that used to sit at the same position
  ([#1250](https://github.com/aminueza/terraform-provider-minio/issues/1250)).
  Removing a rule that is not the last one used to send its neighbour's
  credentials to the wrong remote target and fail the apply. A remote target is
  now identified by its endpoint and target bucket, and a rule keeps its ID
  through its remote target, so rules can be removed or reordered.
- Removing a rule from `minio_s3_bucket_replication` no longer fails with
  `This ARN is in use by an existing configuration`: the remote targets of
  removed rules are deleted after the new configuration is written.
- Destroying `minio_s3_bucket_replication` removes its remote targets instead of
  failing with `remote targets are still present on the bucket`.
- Reading `minio_s3_bucket_replication` no longer fails with `inconsistent
  number of remote target and bucket replication rules` when the bucket has a
  remote target that no rule uses
  ([#1255](https://github.com/aminueza/terraform-provider-minio/issues/1255)).
  The provider logs a warning, and the next apply that changes the resource, or
  destroying it, removes the target.
- Two `minio_s3_bucket_replication` rules that replicate to the same bucket on
  the same endpoint are now rejected before any remote target is created or
  updated.

### Security

- Bumped `golang.org/x/net` from 0.60.0 to 0.62.0 for
  [GO-2026-6860](https://pkg.go.dev/vuln/GO-2026-6860) and
  [GO-2026-6866](https://pkg.go.dev/vuln/GO-2026-6866) in `x/net/html`. The
  provider does not import `x/net/html`, so released binaries were not
  affected; the bump clears the advisories from the dependency scan.

## [3.45.1] - 2026-10-26

### Changed

- Bumped `github.com/minio/minio-go/v7` from 7.3.0 to 7.4.1
  ([#1232](https://github.com/aminueza/terraform-provider-minio/pull/1232)).
  It no longer replaces an STS `DurationSeconds` below 3600 with 3600.
  `minio_sts_credentials` keeps rejecting values below 3600, and the
  `duration_seconds` description no longer gives the old client behaviour as
  the reason.
- Bumped `google.golang.org/grpc` from 1.83.2 to 1.84.0
  ([#1231](https://github.com/aminueza/terraform-provider-minio/pull/1231)).
- Bumped `google.golang.org/protobuf` from 1.36.11 to 1.36.12
  ([#1233](https://github.com/aminueza/terraform-provider-minio/pull/1233)).

### Security

- Bumped the Go toolchain from go1.26.9 to go1.26.10, which fixes
  [GO-2026-6809](https://pkg.go.dev/vuln/GO-2026-6809): `crypto/x509`
  trusted compromised intermediate certificates. Release binaries are built
  with this toolchain, so the fix reaches the TLS connections the provider
  opens to MinIO.

## [3.45.0] - 2026-10-13

### Added

- `minio_region` can now be set from the `MINIO_REGION` environment variable,
  like the other provider settings. Backends that check the signing region,
  such as Backblaze B2 and Hetzner Object Storage, could only be configured
  through the provider block before
  ([#1174](https://github.com/aminueza/terraform-provider-minio/issues/1174)).

### Changed

- Bumped `golang.org/x/sync` from 0.23.0 to 0.24.0
  ([#1222](https://github.com/aminueza/terraform-provider-minio/pull/1222)).
- Bumped the Go toolchain to go1.26.9
  ([#1221](https://github.com/aminueza/terraform-provider-minio/pull/1221)).

### Fixed

- Destroying a `minio_iam_group`, including the old group of a replacement
  after a rename, now confirms that MinIO no longer lists the group and removes
  it again while it does. CI saw a group answer a successful removal and stay
  listed for more than six seconds, so Terraform recorded it as destroyed while
  it still existed. A group still listed after six attempts now fails the
  destroy instead of being dropped from state
  ([#1218](https://github.com/aminueza/terraform-provider-minio/pull/1218)).

### Security

- Bumped `golang.org/x/net` from 0.58.0 to 0.60.0, which fixes four HTTP/2
  vulnerabilities that `govulncheck` finds reachable from the provider through
  the plugin server: an HPACK encoder race that crashes the server
  ([GO-2026-6617](https://pkg.go.dev/vuln/GO-2026-6617)), a double flow-control
  refund ([GO-2026-6612](https://pkg.go.dev/vuln/GO-2026-6612)), CPU exhaustion
  from repeated window changes
  ([GO-2026-6611](https://pkg.go.dev/vuln/GO-2026-6611)) and memory exhaustion
  from trailer headers ([GO-2026-6603](https://pkg.go.dev/vuln/GO-2026-6603)).
  `golang.org/x/crypto`, `x/mod`, `x/sys` and `x/text` move to the versions it
  requires.

## [3.44.0] - 2026-10-02

### Changed

- With `s3_compat_mode = true`, a read the backend cannot answer now leaves the
  resource in state with the attributes the last write stored, where it emptied
  them. Emptying them reproduced the perpetual diff of
  [#1173](https://github.com/aminueza/terraform-provider-minio/issues/1173),
  regressed CORS on a backend without it, and reset `ForceNew` identity
  attributes such as `name`, `bucket` and `endpoint`, which forced a replacement
  and then failed the delete. The warning naming the feature is unchanged
  ([#1198](https://github.com/aminueza/terraform-provider-minio/pull/1198)).
- With `s3_compat_mode = true`, a 405 `MethodNotAllowed` response is treated as
  a missing feature on the bucket sub-resources and on writes, but no longer on
  the object-level reads of `minio_s3_object`, `minio_s3_object_tags`,
  `minio_s3_object_legal_hold` and `minio_s3_object_retention`. A GET or HEAD
  whose `versionId` is a delete marker is answered with 405, so there it is an
  answer about the object rather than an absent feature, and absorbing it
  reported an object as readable when it is gone. A 501 `NotImplemented`
  response is still treated as a missing feature on every resource, and every
  such response is an error with the flag off
  ([#1198](https://github.com/aminueza/terraform-provider-minio/pull/1198)).
- The `s3_compat_mode` provider attribute now describes those two rules, and
  states that the admin API resources `minio_ilm_tier` and
  `minio_s3_bucket_quota` are recognised by error code alone, because the admin
  client reports no HTTP status
  ([#1198](https://github.com/aminueza/terraform-provider-minio/pull/1198)).
- Bumped `github.com/hashicorp/awspolicyequivalence` from 1.7.0 to 1.8.0. The
  release rewrites `interface{}` as `any`, requires Go 1.26 and moves its
  indirect `aws-sdk-go-v2` dependency to 1.47.0; the policy comparison the
  provider uses to suppress diffs between equivalent policies is unchanged
  ([#1182](https://github.com/aminueza/terraform-provider-minio/pull/1182)).
- Bumped `github.com/dustin/go-humanize` from 1.0.1 to 1.1.0. `Bytes()` now
  rounds once at the target precision instead of twice, which changes the
  rendering of values at a `.x5` boundary such as `10.5GB`, shown as `11 GB`
  where 1.0.1 showed `10 GB`. The provider renders `bandwidth_limit` on
  `minio_s3_bucket_replication` with it, see
  [#1187](https://github.com/aminueza/terraform-provider-minio/issues/1187)
  ([#1181](https://github.com/aminueza/terraform-provider-minio/pull/1181)).
- `minio_s3_bucket_replication` now stores `bandwidth_limit` in state as the
  exact number of bytes per second the server reports, for example
  `10500000000`, where it used to store a rounded rendering such as `10 GB`.
  The configuration keeps accepting suffixes such as `100M` or `1.5G`. A state
  written by an older release shows a one-time diff on the next refresh, and no
  request goes to the server for it
  ([#1187](https://github.com/aminueza/terraform-provider-minio/issues/1187)).

### Fixed

- Deleting an empty bucket with `force_destroy` now works on backends that
  do not support versioned object listing (e.g. Garage), by falling back to
  a plain listing when the versioned call returns `NotImplemented` or `501`
  ([#1174](https://github.com/aminueza/terraform-provider-minio/issues/1174)).
- `minio_s3_bucket_anonymous_access` now sets its id only after the policy has
  been written. It set the id first, so a backend that rejected the write left a
  resource in state for one that was never created, and the next plan read it
  back
  ([#1173](https://github.com/aminueza/terraform-provider-minio/issues/1173)).
- `minio_s3_bucket_replication` no longer ignores a change to `bandwidth_limit`
  that rounds to the same two-digit rendering as the current value, such as
  `1000MB` to `1040MB`. The diff suppression compared rendered strings, so the
  change never reached the server. It now compares the parsed byte counts, so
  the result no longer depends on how `go-humanize` rounds a rendering
  ([#1187](https://github.com/aminueza/terraform-provider-minio/issues/1187)).
- `minio_s3_bucket_lifecycle` and `minio_ilm_policy` now treat a `204 No Content`
  answer to `GetBucketLifecycle` as "no lifecycle configuration", the same as
  `NoSuchLifecycleConfiguration`. Garage answers 204 on a bucket without one,
  and the provider failed every create there with
  `reading existing lifecycle: 204 No Content`, so no rule could be managed on
  Garage, including the Expiration and AbortIncompleteMultipartUpload rules it
  supports. The check now reads the typed error instead of its message text
  ([#1205](https://github.com/aminueza/terraform-provider-minio/issues/1205)).
- Importing a `minio_s3_bucket` now works on a backend without bucket policies,
  such as Garage. The import derives `acl` from the bucket policy and failed on
  `NotImplemented`; a backend that cannot hold a policy can only hold the
  default, so the bucket is imported as `private`. Any other policy error still
  fails the import. Importing a bucket that does not exist now says so by name,
  where it reported `Bucket name cannot be empty`
  ([#1206](https://github.com/aminueza/terraform-provider-minio/issues/1206)).
- `data.minio_s3_bucket` no longer reports `versioning_enabled = false`,
  `object_lock_enabled = false` and an empty `policy` when it fails to read
  them. It ignored the errors of those three reads, so a permission or network
  error looked like a bucket with versioning off and no policy. An error now
  fails the read; a bucket without object lock still reads as `false`. With
  `s3_compat_mode = true`, a backend that does not implement one of the three
  calls returns the zero value with a warning that names the attribute
  ([#1207](https://github.com/aminueza/terraform-provider-minio/issues/1207)).
- `minio_ilm_tier` no longer crashes the provider when `type` names a backend
  whose configuration block is missing, such as `type = "s3"` with no
  `s3_config` block. Create and update indexed the block's first element
  without checking that it existed, which crashed the whole provider process.
  They now return an error naming the block that is required
  ([#1200](https://github.com/aminueza/terraform-provider-minio/issues/1200)).

## [3.43.0] - 2026-09-15

### Added

- `minio_access_keys` data source, which lists the access keys a server holds
  grouped by identity provider, with an optional `users` filter. It reports
  identifiers and metadata only; the MinIO APIs behind it never return secret
  material. The OpenID group covers both the credential a login mints and the
  service accounts created under it, told apart by `kind`, and it asks for every
  configured OpenID provider rather than the default one alone.
  `identity_providers` defaults to `builtin`, because MinIO answers a listing
  request for an identity provider it does not run with an error rather than an
  empty list
  ([#1144](https://github.com/aminueza/terraform-provider-minio/issues/1144)).
- `minio_kms_keys` data source, which lists the keys the configured KMS holds
  and takes an optional `pattern` glob. Community MinIO serves key listing
  whenever a KMS is configured, so this is not limited to AIStor
  ([#1145](https://github.com/aminueza/terraform-provider-minio/issues/1145)).

### Changed

- Bumped `golang.org/x/sync` from 0.22.0 to 0.23.0
  ([#1165](https://github.com/aminueza/terraform-provider-minio/pull/1165)).
- Bumped the Go toolchain to go1.26.8
  ([#1167](https://github.com/aminueza/terraform-provider-minio/pull/1167)).

### Fixed

- `minio_accesskey` no longer loses its attached `policy` when the secret is
  rotated. MinIO's `UpdateServiceAccount` reads a request that omits the policy
  field as "no session policy" and detaches whatever is attached, and the
  provider sent status, secret and description changes as separate calls, none
  of which carried the policy. Rotating a secret through
  `secret_key_wo_version`, or changing only the status or the description, threw
  away a policy the configuration never asked to remove. Clearing a policy on
  purpose still works
  ([#1176](https://github.com/aminueza/terraform-provider-minio/pull/1176)).

## [3.42.0] - 2026-09-11

### Added

- `minio_sts_credentials` ephemeral resource: mints temporary credentials
  through STS AssumeRole without writing them to Terraform state. Use it to
  configure another provider instance or to feed a write-only attribute.
  `duration_seconds` accepts 3600 or more, since the MinIO client library
  replaces lower values with 3600. The resource requires a provider configured
  with static credentials: it refuses to run when the provider uses
  `assume_role`, `assume_role_with_web_identity` or a session token, because it
  would otherwise issue credentials outside the scope those establish, and
  MinIO rejects AssumeRole made with temporary credentials. Every Terraform
  operation opens the resource and mints a new server-side session that lives
  until it expires. Requires Terraform 1.10 or later
  ([#1146](https://github.com/aminueza/terraform-provider-minio/issues/1146)).

### Changed

- The provider is now served through `terraform-plugin-mux`, combining the
  existing SDKv2 resources and data sources with a plugin-framework half that
  serves ephemeral resources. Every existing resource and data source is
  unchanged; the provider now speaks protocol 6, which Terraform 1.0 and later
  already negotiate.

### Fixed

- `minio_sts_credentials` now uses the provider TLS settings. The request went
  out on the default HTTP client, so `minio_insecure`, `minio_cacert_file`,
  `minio_cert_file`, `minio_key_file` and `request_timeout_seconds` were all
  ignored. Against a server with a private certificate authority the resource
  failed with `x509: certificate signed by unknown authority` while every other
  resource worked. The request now also stops when Terraform is interrupted
  ([#1151](https://github.com/aminueza/terraform-provider-minio/issues/1151)).
- `MINIO_REQUEST_TIMEOUT_SECONDS`, `MINIO_MAX_RETRIES` and `MINIO_RETRY_DELAY_MS`
  now set `request_timeout_seconds`, `max_retries` and `retry_delay_ms`. The
  three attributes declared a static default beside the environment lookup, and
  the static default won, so the variables never took effect. A deployment that
  already sets one of them gets the value it asked for after this upgrade, where
  before it got 30, 6 and 1000
  ([#1149](https://github.com/aminueza/terraform-provider-minio/issues/1149)).
- A value that is not a whole number now stops every command that loads the
  provider, `destroy` included, instead of being ignored. The error names the
  variable: `MINIO_MAX_RETRIES must be a whole number, got "abc"`.
- `request_timeout_seconds` of 0 or less falls back to 30. It used to reach the
  HTTP transport, where every call then failed with a misleading `i/o timeout`.
  `minio_health_status` fell back to 10 seconds in that case and now uses 30 too.
- `retry_delay_ms` is not the base delay between retries, as its description
  said. It caps the wait at 20 times its value in milliseconds, and the wait
  itself is random and doubles with each attempt. The description and the
  documentation now say so. The retry behaviour is unchanged.

## [3.41.1] - 2026-09-03

### Changed

- Bumped `github.com/minio/madmin-go/v4` from 4.10.3 to 4.10.5
  ([#1130](https://github.com/aminueza/terraform-provider-minio/pull/1130)).
- Bumped `golang.org/x/crypto` from 0.55.0 to 0.56.0
  ([#1137](https://github.com/aminueza/terraform-provider-minio/pull/1137)).
- Bumped `google.golang.org/grpc` from 1.82.1 to 1.83.1
  ([#1136](https://github.com/aminueza/terraform-provider-minio/pull/1136)).

### Fixed

- Made `TestAccMinioIAMUser_import` trailing plans deterministic
  ([#1129](https://github.com/aminueza/terraform-provider-minio/pull/1129)).

## [3.41.0] - 2026-08-26

### Changed

- `minio_iam_group`: changing `name` now recreates the group (`ForceNew`).
  MinIO has no rename operation; before this change a rename was silently
  ignored and Terraform state diverged from the server
  ([#1127](https://github.com/aminueza/terraform-provider-minio/pull/1127)).

### Fixed

- `minio_iam_group`: `force_destroy` now actually deletes a group that still has
  members, and no longer fires during ordinary updates (previously an apply that
  changed any other attribute on a group carrying the flag deleted the group and
  failed with `Provider produced inconsistent result after apply`) ([#1113](https://github.com/aminueza/terraform-provider-minio/pull/1113)).
- `minio_iam_group`: deleting a group that still has members now waits for the
  membership to clear and then fails with a clear error pointing at
  `force_destroy`, instead of silently leaving the group behind on the server
  ([#1109](https://github.com/aminueza/terraform-provider-minio/pull/1109)).
- Error messages no longer contain literal printf verbs such as
  `error updating IAM Group %s: %s`; twenty-one messages across IAM group,
  IAM user, service account and bucket policy resources now state the
  operation plainly ([#1121](https://github.com/aminueza/terraform-provider-minio/pull/1121)).
- `minio_config_history` and `minio_license_info` reads against servers that
  do not serve those admin APIs (community MinIO) now return within seconds
  instead of retrying for minutes before reporting the graceful fallback
  ([#1126](https://github.com/aminueza/terraform-provider-minio/pull/1126)).

## [3.40.1] - 2026-08-04

### Fixed

- `minio_s3_bucket_anonymous_access` and `minio_s3_bucket`'s `acl` now write
  the canned anonymous policies `mc` recognizes, so `mc anonymous get` reports
  `download`, `upload` and `public` instead of `custom`. `public-read-write`
  also grants `s3:GetObject`, which it never did before (anonymous `GET`
  returned `403`). Re-apply your configuration to replace the old policies;
  this is a plain `PutBucketPolicy`, with no recreate
  ([#1094](https://github.com/aminueza/terraform-provider-minio/pull/1094)).

### Removed

- The AIStor-specific anonymous policies, which could not be applied on any
  backend. `minio_edition` and `minio_server_info.edition` are unchanged
  ([#1094](https://github.com/aminueza/terraform-provider-minio/pull/1094)).

### Security

- Vulnerability reports now flow exclusively through
  [GitHub Private Vulnerability Reporting](https://github.com/aminueza/terraform-provider-minio/security/advisories/new);
  the issue template that created public "security" issues was removed
  ([#1090](https://github.com/aminueza/terraform-provider-minio/pull/1090),
  [#1091](https://github.com/aminueza/terraform-provider-minio/pull/1091)).

## [3.40.0] - 2026-08-03

### Security

- **`minio_s3_bucket_anonymous_access` with `access_type = "public"` granted
  anonymous callers bucket administration** — `s3:PutBucketPolicy`,
  `s3:DeleteBucketPolicy`, `s3:DeleteBucket` and `s3:CreateBucket` — in
  addition to object read/write. Any unauthenticated client could rewrite the
  bucket policy or delete the bucket. Fixed in
  [#1085](https://github.com/aminueza/terraform-provider-minio/pull/1085).

  **Upgrading the provider alone is not enough.** The corrected policy is only
  written when the resource is re-applied: after upgrading, run
  `terraform apply` against every workspace that manages an
  `access_type = "public"` bucket. The rewrite is a plain `PutBucketPolicy` —
  no recreate, and no change to who can read or write objects. To verify,
  `mc anonymous get-json <alias>/<bucket>` should list no `s3:*Bucket*` actions
  beyond `s3:GetBucketLocation`, `s3:ListBucket` and
  `s3:ListBucketMultipartUploads`. Only buckets using `access_type = "public"`
  are affected; `public-read`, `public-write`, `public-read-write` and custom
  policies are not.

## [3.39.0] - 2026-08-02

### Added

- Support for MinIO servers that require **admin API v4**, by migrating from
  `madmin-go/v3` to `madmin-go/v4`. Servers that rejected the provider with
  `Server expects client requests with 'admin' API version 'v4'` now work
  ([#1074](https://github.com/aminueza/terraform-provider-minio/pull/1074)).

### Changed

- Against servers that only speak admin API v3, each admin request first tries
  v4 and falls back to v3 after a `426 Upgrade Required` response. Deployments
  on older MinIO servers that notice added latency per admin operation can set
  the `MADMIN_API_VERSION=v3` environment variable on the machine running
  Terraform to skip the fallback entirely.

[Unreleased]: https://github.com/aminueza/terraform-provider-minio/compare/v3.50.0...HEAD
[3.50.0]: https://github.com/aminueza/terraform-provider-minio/compare/v3.49.1...v3.50.0
[3.49.1]: https://github.com/aminueza/terraform-provider-minio/compare/v3.49.0...v3.49.1
[3.49.0]: https://github.com/aminueza/terraform-provider-minio/compare/v3.48.2...v3.49.0
[3.48.2]: https://github.com/aminueza/terraform-provider-minio/compare/v3.48.1...v3.48.2
[3.48.1]: https://github.com/aminueza/terraform-provider-minio/compare/v3.48.0...v3.48.1
[3.48.0]: https://github.com/aminueza/terraform-provider-minio/compare/v3.47.0...v3.48.0
[3.47.0]: https://github.com/aminueza/terraform-provider-minio/compare/v3.46.4...v3.47.0
[3.46.4]: https://github.com/aminueza/terraform-provider-minio/compare/v3.46.3...v3.46.4
[3.46.3]: https://github.com/aminueza/terraform-provider-minio/compare/v3.46.2...v3.46.3
[3.46.2]: https://github.com/aminueza/terraform-provider-minio/compare/v3.46.1...v3.46.2
[3.46.1]: https://github.com/aminueza/terraform-provider-minio/compare/v3.46.0...v3.46.1
[3.46.0]: https://github.com/aminueza/terraform-provider-minio/compare/v3.45.1...v3.46.0
[3.45.1]: https://github.com/aminueza/terraform-provider-minio/compare/v3.45.0...v3.45.1
[3.45.0]: https://github.com/aminueza/terraform-provider-minio/compare/v3.44.0...v3.45.0
[3.44.0]: https://github.com/aminueza/terraform-provider-minio/compare/v3.43.0...v3.44.0
[3.43.0]: https://github.com/aminueza/terraform-provider-minio/compare/v3.42.0...v3.43.0
[3.42.0]: https://github.com/aminueza/terraform-provider-minio/compare/v3.41.1...v3.42.0
[3.41.1]: https://github.com/aminueza/terraform-provider-minio/compare/v3.41.0...v3.41.1
[3.41.0]: https://github.com/aminueza/terraform-provider-minio/compare/v3.40.1...v3.41.0
[3.40.1]: https://github.com/aminueza/terraform-provider-minio/compare/v3.40.0...v3.40.1
[3.40.0]: https://github.com/aminueza/terraform-provider-minio/compare/v3.39.0...v3.40.0
[3.39.0]: https://github.com/aminueza/terraform-provider-minio/compare/v3.38.6...v3.39.0
