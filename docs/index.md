---
page_title: "Provider: Minio"
description: Manage Minio with Terraform.
---

# Minio Provider

The Minio provider manages [MinIO](https://min.io/) object storage with Terraform, from bucket and object operations to identity management and server configuration. It talks to both the MinIO S3 API and the Admin API, so a single configuration can provision storage and administer the server behind it.

It ships a broad set of resources and data sources. On the storage side, it manages S3 buckets with versioning, policies, lifecycle (ILM), replication, object locking and retention, tagging, CORS, quotas, and encryption, along with objects and their metadata. On the administration side, it covers IAM users, groups, policies, service accounts, and LDAP or OpenID identity providers; bucket and site replication; event notifications for targets such as Kafka, AMQP, MQTT, Elasticsearch, and webhooks; and server settings including audit and logger targets, scanner, heal, and storage classes.

For authentication, the provider accepts static credentials or environment variables and supports STS AssumeRole, OIDC web identity for CI/CD pipelines, and mutual TLS.

Although built for MinIO, the provider also works with other S3-compatible stores. Set `s3_compat_mode` to read a backend that does not implement every feature; users report it working with Cloudflare R2, Backblaze B2, DigitalOcean Spaces, and Hetzner Object Storage.

## Example Provider Configuration

```terraform
provider "minio" {
  // required
  minio_server   = "..."
  minio_user     = "..."
  minio_password = "..."

  // optional
  minio_region      = "..."
  minio_api_version = "..."
  minio_ssl         = "..."
  skip_bucket_tagging = "..."

  // timeout/retry settings
  request_timeout_seconds = 30
  max_retries             = 6
  retry_delay_ms          = 1000
}
```

## Authentication

The Minio provider offers the following methods of providing credentials for
authentication, in this order, and explained below:

- Static API key
- Environment variables

### Static API Key

Static credentials can be provided by adding the `minio_server`, `minio_user` and `minio_password` variables in-line in the
Minio provider block:

Usage:

```hcl
provider "minio" {
  minio_server   = "..."
  minio_user     = "..."
  minio_password = "..."
}
```

### Environment variables

You can provide your configuration via the environment variables representing your minio credentials:

```
$ export MINIO_ENDPOINT="http://myendpoint"
$ export MINIO_USER="244tefewg"
$ export MINIO_PASSWORD="xgwgwqqwv"
```

When using this method, you may omit the
minio `provider` block entirely:

```hcl
resource "minio_s3_bucket" "state_terraform_s3" {
  # .....
}
```

## Provider Arguments

The following arguments are supported in the `provider` block:

* `minio_server` - (Required) MinIO server endpoint in the format `host:port`. Can be sourced from `MINIO_ENDPOINT`.

* `minio_user` - (Optional) MinIO user (or access key). Can be sourced from `MINIO_USER`. Conflicts with `minio_access_key`.

* `minio_password` - (Optional, Sensitive) MinIO password (or secret key). Can be sourced from `MINIO_PASSWORD`. Conflicts with `minio_secret_key`.

* `minio_access_key` - (Optional) MinIO access key. Deprecated: use `minio_user` instead. Can be sourced from `MINIO_ACCESS_KEY`.

* `minio_secret_key` - (Optional, Sensitive) MinIO secret key. Deprecated: use `minio_password` instead. Can be sourced from `MINIO_SECRET_KEY`.

* `minio_session_token` - (Optional, Sensitive) Session token for temporary credentials. Can be sourced from `MINIO_SESSION_TOKEN`.

* `minio_region` - (Optional) Region used for request signing by the S3 client (default: `us-east-1`). Set this to match the region your server expects. S3-compatible stores that enforce a custom region (e.g. Versity Gateway, Hetzner Object Storage) will reject requests signed with the wrong region — set `minio_region` to whatever value your backend is configured with. Can be sourced from `MINIO_REGION`.

* `minio_api_version` - (Optional) MinIO API version (`v2` or `v4`, default: `v4`).

* `minio_ssl` - (Optional) Enable SSL/TLS (default: `false`). Can be sourced from `MINIO_ENABLE_HTTPS`.

* `minio_insecure` - (Optional) Skip SSL certificate verification (default: `false`). Can be sourced from `MINIO_INSECURE`.

* `minio_cacert_file` - (Optional) Path to CA certificate file. Can be sourced from `MINIO_CACERT_FILE`.

* `minio_cert_file` - (Optional) Path to client certificate file. Can be sourced from `MINIO_CERT_FILE`.

* `minio_key_file` - (Optional, Sensitive) Path to client private key file. Can be sourced from `MINIO_KEY_FILE`.

* `minio_debug` - (Optional) Log the headers of every S3 and admin API request and response at the DEBUG level, visible with `TF_LOG=DEBUG`. Signatures, session tokens and SSE-C keys are redacted. Default: `false`. Can be sourced from `MINIO_DEBUG`.

* `skip_bucket_tagging` - (Optional) Skip bucket tagging API calls. Useful when your S3-compatible endpoint does not support tagging (default: `false`). Can be sourced from `MINIO_SKIP_BUCKET_TAGGING`.

* `s3_compat_mode` - (Optional) Tolerate S3 features the backend does not implement. A 501 response is a missing feature everywhere, and a 405 response only on a bucket sub-resource or a write, where it means the backend implements the feature on another method. A read then keeps the resource in state with the attributes the last write stored, and a warning names the feature; a create or an update still fails, naming the feature and this flag (default: `false`). Can be sourced from `MINIO_S3_COMPAT_MODE`. See [S3 Compatibility Mode](#s3-compatibility-mode) below.

* `request_timeout_seconds` - (Optional) HTTP dial, TLS handshake, and response-header timeout in seconds for MinIO API calls (there is no total request deadline). A value of 0 or less falls back to the default of `30`. Can be sourced from `MINIO_REQUEST_TIMEOUT_SECONDS`.

* `max_retries` - (Optional) Maximum number of attempts for operations that retry. A value of 0 or less falls back to the default of `6`. Can be sourced from `MINIO_MAX_RETRIES`.

* `retry_delay_ms` - (Optional) Upper bound on the wait between retries, as one twentieth of that bound in milliseconds. The wait itself is random and doubles with each attempt. The default of `1000` caps the wait at 20 seconds. A value of 0 or less falls back to the default. Can be sourced from `MINIO_RETRY_DELAY_MS`.

* `assume_role` - (Optional) Configuration block for STS AssumeRole. See [Assume Role](#assume-role) below.

* `assume_role_with_web_identity` - (Optional) Configuration block for OIDC-based authentication. See [Web Identity](#assume-role-with-web-identity) below.

## Assume Role

Use `assume_role` to exchange static credentials for short-lived STS session credentials:

```terraform
provider "minio" {
  minio_server   = "minio.example.com"
  minio_user     = var.access_key
  minio_password = var.secret_key
  minio_ssl      = true

  assume_role {
    role_arn         = "arn:minio:iam:::role/terraform"
    session_name     = "terraform"
    duration_seconds = 3600
  }
}
```

### Assume Role Arguments

* `role_arn` - (Optional) ARN of the role to assume. Can be sourced from `MINIO_ASSUME_ROLE_ARN`.
* `session_name` - (Optional) Session name (default: `terraform`).
* `duration_seconds` - (Optional) Session duration in seconds (default: `3600`).
* `policy` - (Optional) IAM policy JSON to scope down permissions.
* `external_id` - (Optional) External ID for cross-account assumption.

## Assume Role with Web Identity

Use `assume_role_with_web_identity` for passwordless authentication with OIDC tokens from CI/CD platforms like GitHub Actions or GitLab CI:

```terraform
provider "minio" {
  minio_server = "minio.example.com"
  minio_ssl    = true

  assume_role_with_web_identity {
    web_identity_token = var.oidc_token
  }
}
```

Or using a token file (common in Kubernetes):

```terraform
provider "minio" {
  minio_server = "minio.example.com"
  minio_ssl    = true

  assume_role_with_web_identity {
    web_identity_token_file = "/var/run/secrets/tokens/minio"
  }
}
```

### Web Identity Arguments

* `web_identity_token` - (Optional, Sensitive) OIDC/JWT token. Can be sourced from `MINIO_WEB_IDENTITY_TOKEN`.
* `web_identity_token_file` - (Optional) Path to token file. Can be sourced from `MINIO_WEB_IDENTITY_TOKEN_FILE`.
* `duration_seconds` - (Optional) Session duration in seconds (default: `3600`).

## S3 Compatibility Mode

This provider is built for MinIO but also works with other S3-compatible storage backends. Enable `s3_compat_mode` to read a backend that does not implement every feature:

```terraform
provider "minio" {
  minio_server   = "fsn1.your-objectstorage.com"
  minio_user     = var.access_key
  minio_password = var.secret_key
  minio_ssl      = true

  s3_compat_mode = true
}
```

A missing feature is recognised from the typed response the backend returns: the S3 error code `NotImplemented`, or the HTTP status 501. The code `MethodNotAllowed` (405) counts as a missing feature on the bucket sub-resources and on writes, where it means the backend implements the feature on another method. On the object-level reads a 405 is a real answer instead, because S3 and MinIO answer a GET or HEAD whose `versionId` is a delete marker with 405, so those reads still fail. Admin API calls, such as ILM tiers and bucket quota, are recognised from both the error code and HTTP status (`madmin.ErrorResponse` carries `Code` and `StatusCode`). What the flag does with a missing feature is the same for every resource:

- **Read** — the resource stays in state with the attributes the provider last managed to write, and the provider logs a warning that names the feature and points at `s3_compat_mode`. The resource is never removed from state, because that would plan a create which fails the same way. The attributes are not emptied either, because a read the backend cannot answer says nothing about what the write stored: resetting them would manufacture a diff that the next successful read removes again, and would force a replacement on the attributes that cannot be changed. While the backend keeps ignoring the feature, the plan stays empty.
- **Create and Update** — the operation still fails, and the error names the feature and points at `s3_compat_mode` instead of showing the backend's raw XML. `s3_compat_mode` never skips a write: a bucket policy, a retention rule or an encryption configuration that was silently dropped is worse than an error.
- **With the flag off** — every such response is an error, exactly as it is on MinIO.

This applies to the whole S3 surface: bucket notifications, CORS, object lock and bucket retention, object legal hold and object retention, lifecycle rules, bucket policy and anonymous access, bucket versioning, bucket encryption, bucket replication, object tagging and object metadata. ILM tiers and bucket quota are covered as well, although they are read through the admin API rather than through S3.

### Tested S3-Compatible Backends

All non-MinIO backends should use `s3_compat_mode = true`. This single flag handles all unsupported features including tagging.

Continuous integration runs the full acceptance suite against MinIO, and on every pull request it also runs the S3 subset of that suite against [Garage](https://garagehq.deuxfleurs.fr/), a non-MinIO S3 implementation. `testdata/multi-backend/support.json` in the repository records which resources each continuously tested backend supports, and drives what that job runs and what it skips. A scheduled workflow runs the same subset against Cloudflare R2, Backblaze B2, DigitalOcean Spaces, and Hetzner Object Storage when the repository holds credentials for them; until it does, those backends are reported by users, as are the other backends in this table.

| Backend | Buckets | Objects | Policies | Versioning | Tags | Notifications | CORS | Object Lock | Lifecycle |
|---------|---------|---------|----------|------------|------|---------------|------|-------------|-----------|
| **MinIO** | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ | ✅ |
| **Garage** | ✅ | ✅ | ❌ | ❌ | ⚠️ | ❌ | ⚠️ | ❌ | ⚠️ |
| **Hetzner Object Storage** | ✅ | ✅ | ✅ | ✅ | ⚠️ | ❌ | ❌ | ❌ | ❌ |
| **Cloudflare R2** | ✅ | ✅ | ✅ | ❌ | ❌ | ❌ | ✅ | ❌ | ✅ |
| **Backblaze B2** | ✅ | ✅ | ✅ | ✅ | ❌ | ❌ | ✅ | ✅ | ✅ |
| **DigitalOcean Spaces** | ✅ | ✅ | ✅ | ✅ | ❌ | ❌ | ✅ | ❌ | ✅ |
| **Versity Gateway** | ✅ | ✅ | ✅ | ✅ | ⚠️ | ❌ | ❌ | ✅ | ❌ |

-> **Note on region:** Some backends (including Versity Gateway and Hetzner) reject requests signed with the wrong region. Set `minio_region` to whatever region your backend is configured with — for example `minio_region = "us-east-1"` for Hetzner, or `minio_region = "custom-region"` for Versity if configured that way.

✅ = Fully supported
⚠️ = Partial support (may return errors on some operations)
❌ = Not supported by backend (readable with `s3_compat_mode = true`, which keeps the attributes the last write stored; a write to it still fails)

-> **Note:** MinIO-specific features (IAM, server configuration, site replication, notification targets, audit logging) require a MinIO server and are not available on other S3 backends, and `s3_compat_mode` does not make them available. The legacy `skip_bucket_tagging` flag continues to work independently.

## LDAP Integration

This provider supports attaching IAM policies to LDAP users and groups. Before using LDAP resources, ensure your MinIO server is configured with LDAP authentication.

### Prerequisites

1. MinIO server with LDAP configured
2. LDAP Distinguished Names (DNs) for users and groups

### Example

```terraform
# Attach a policy to an LDAP group
resource "minio_iam_ldap_group_policy_attachment" "example" {
  group_dn    = "cn=developers,ou=groups,dc=example,dc=com"
  policy_name = "readwrite"
}

# Attach a policy to an LDAP user
resource "minio_iam_ldap_user_policy_attachment" "example" {
  user_dn     = "cn=john,ou=users,dc=example,dc=com"
  policy_name = "admin"
}
```

For a complete example, see the [examples/ldap](../examples/ldap) directory.
