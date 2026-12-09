<p align="center">
  <a href="https://registry.terraform.io/providers/aminueza/minio/latest">
    <img src=".github/assets/logo.png" alt="Terraform Provider for MinIO" width="180">
  </a>
</p>

<h1 align="center">Terraform Provider for MinIO</h1>

<p align="center">
  Manage <a href="https://min.io">MinIO</a> and S3-compatible object storage as code
</p>

<p align="center">
  <a href="https://registry.terraform.io/providers/aminueza/minio/latest">
    <img alt="Terraform Registry" src="https://img.shields.io/badge/dynamic/json?query=%24.version&url=https%3A%2F%2Fregistry.terraform.io%2Fv1%2Fproviders%2Faminueza%2Fminio&label=registry&logo=terraform&color=7B42BC">
  </a>
  <a href="https://github.com/aminueza/terraform-provider-minio/actions/workflows/go.yml?query=branch%3Amain">
    <img alt="CI" src="https://img.shields.io/github/actions/workflow/status/aminueza/terraform-provider-minio/go.yml?branch=main&label=ci">
  </a>
  <a href="https://app.codecov.io/gh/aminueza/terraform-provider-minio/tree/main" > 
    <img src="https://codecov.io/gh/aminueza/terraform-provider-minio/branch/main/graph/badge.svg?token=VwVse1EyIU"/> 
  </a>
  <a href="go.mod">
    <img alt="Go version" src="https://img.shields.io/github/go-mod/go-version/aminueza/terraform-provider-minio">
  </a>
  <a href="LICENSE">
    <img alt="License" src="https://img.shields.io/badge/license-AGPL--3.0-blue">
  </a>
</p>

<p align="center">
  <a href="https://registry.terraform.io/providers/aminueza/minio/latest/docs"><b>Docs</b></a>
  &nbsp;·&nbsp;
  <a href="./examples"><b>Examples</b></a>
  &nbsp;·&nbsp;
  <a href="./.github/VISION.md"><b>Roadmap</b></a>
  &nbsp;·&nbsp;
  <a href="https://github.com/aminueza/terraform-provider-minio/discussions"><b>Discussions</b></a>
  &nbsp;·&nbsp;
  <a href="./.github/SECURITY.md"><b>Security</b></a>
</p>

---

Provision and manage [MinIO](https://min.io) with the same Terraform workflow you already use for the rest of your infrastructure. Define buckets, IAM users and policies, lifecycle and replication rules, encryption, and server configuration in HCL, then `plan` and `apply`. The provider talks to the MinIO S3 and Admin APIs directly and also drives other S3-compatible backends through a single compatibility switch.

## Highlights

- **Broad coverage**: resources and data sources spanning buckets and objects, IAM, ILM, replication, encryption, notifications, and server and cluster configuration.
- **Proven in production**: over 22 million downloads on the [Terraform Registry](https://registry.terraform.io/providers/aminueza/minio/latest), with frequent releases.
- **Flexible auth**: static keys, environment variables, STS AssumeRole, OIDC web identity (passwordless CI/CD), and mTLS.
- **Works beyond MinIO**: set `s3_compat_mode = true` to target Cloudflare R2, Backblaze B2, DigitalOcean Spaces, Hetzner Object Storage, and other S3-compatible stores. Continuous integration exercises MinIO and Garage; the other stores are reported by users (see [S3-compatible backends](#s3-compatible-backends)).
- **Import almost everywhere**: nearly all resources support `terraform import`, so you can bring existing infrastructure under management; a few stateless action resources do not.
- **AI-agent ready**: ships a [Claude Code](https://docs.claude.com/en/docs/claude-code) skill and an [`AGENTS.md`](./AGENTS.md) so coding agents produce correct configuration out of the box.

## Quick start

Pin the provider and describe what you want. The example below creates a bucket, a user, a policy scoped to that bucket, and attaches the two:

```hcl
terraform {
  required_providers {
    minio = {
      source  = "aminueza/minio"
      version = "~> 3.0"
    }
  }
}

provider "minio" {
  minio_server   = "localhost:9000"
  minio_user     = "minio"
  minio_password = "minio123"
}

resource "minio_s3_bucket" "app" {
  bucket = "app-data"
  acl    = "private"
}

resource "minio_iam_user" "app" {
  name = "app"
}

resource "minio_iam_policy" "app" {
  name   = "app-read-write"
  policy = <<-EOT
  {
    "Version": "2012-10-17",
    "Statement": [{
      "Effect": "Allow",
      "Action": ["s3:GetObject", "s3:PutObject"],
      "Resource": ["${minio_s3_bucket.app.arn}/*"]
    }]
  }
  EOT
}

resource "minio_iam_user_policy_attachment" "app" {
  user_name   = minio_iam_user.app.name
  policy_name = minio_iam_policy.app.name
}
```

```sh
terraform init
terraform apply
```

Credentials can also come from `MINIO_ENDPOINT`, `MINIO_USER`, and `MINIO_PASSWORD` instead of the `provider` block. See the [provider configuration](https://registry.terraform.io/providers/aminueza/minio/latest/docs) for every argument, and the [`examples`](./examples) directory for buckets, groups, service accounts, LDAP, and more.

## What you can manage

| Area | Resources include |
|------|-------------------|
| **Buckets & objects** | `s3_bucket`, `s3_object`, versioning, lifecycle, replication, CORS, quota, object lock, retention, tags, notifications, anonymous access |
| **IAM** | users, groups, policies, service accounts, group and policy attachments, LDAP and OpenID identity providers |
| **Encryption & KMS** | server-side encryption, `kms_key` |
| **Lifecycle (ILM)** | `ilm_policy`, `ilm_tier` |
| **Notifications & audit** | AMQP, Kafka, MQTT, MySQL, NATS, NSQ, Postgres, Redis, Elasticsearch, and webhook targets; audit and logger webhooks |
| **Server & cluster** | API, region, scanner, storage class, and heal config; site replication; pool decommission and rebalance; batch jobs |

Every area is mirrored by read-only data sources. Browse the full list in the [Terraform Registry documentation](https://registry.terraform.io/providers/aminueza/minio/latest/docs).

## S3-compatible backends

The provider is built for MinIO but works with other S3-compatible stores. Set `s3_compat_mode = true` for a backend that does not implement every S3 feature. A read of a feature the backend does not implement then keeps the resource in state with the attributes the last write stored and logs a warning naming the feature. A create or an update of such a feature still fails, with an error that names the feature and the flag, because a policy or an encryption setting that is silently dropped is worse than an error:

```hcl
provider "minio" {
  minio_server   = "fsn1.your-objectstorage.com"
  minio_user     = var.access_key
  minio_password = var.secret_key
  minio_ssl      = true
  s3_compat_mode = true
}
```

Continuous integration runs the full acceptance suite against MinIO, and on every pull request it also runs the S3 subset of the suite against [Garage](https://garagehq.deuxfleurs.fr/) (the image pinned in [`docker-compose.multi-backend.yml`](./docker-compose.multi-backend.yml)), a non-MinIO S3 implementation. Which resources work on which backend is recorded in [`testdata/multi-backend/support.json`](./testdata/multi-backend/support.json), and that record decides what the Garage job runs and what it skips.

Cloudflare R2, Backblaze B2, DigitalOcean Spaces, and Hetzner Object Storage have a scheduled workflow, `Hosted S3 Backends`, that runs the same S3 subset against each of them once a week when the repository holds credentials for that service; a service without credentials is skipped, so until they are configured these stores are reported by users and not exercised by continuous integration. Versity Gateway is reported by users only. The [provider docs](https://registry.terraform.io/providers/aminueza/minio/latest/docs) carry notes on region signing.

## Use with AI coding agents

This repository ships a [Claude Code](https://docs.claude.com/en/docs/claude-code) skill in [`skills/terraform-minio`](./skills/terraform-minio) that turns natural-language requests (for example, *"give this app a read-only key for the backups bucket"*) into correct `aminueza/minio` HCL and drives Terraform through a safe **plan → confirm → apply** workflow. Read operations run freely; mutating operations are gated behind a reviewed plan and explicit confirmation.

```sh
# Available in every project:
cp -R skills/terraform-minio ~/.claude/skills/

# Or scoped to this repo:
mkdir -p .claude/skills && cp -R skills/terraform-minio .claude/skills/
```

An [`AGENTS.md`](./AGENTS.md) at the repository root gives any agent the conventions, argument names, and error-handling patterns it needs to contribute here.

## Installing

Released builds are published to the [Terraform Registry](https://registry.terraform.io/providers/aminueza/minio/latest); the `required_providers` block above is all you need. Prebuilt binaries are also on the [Releases page](https://github.com/aminueza/terraform-provider-minio/releases).

To build and install from source, [install Task](https://taskfile.dev/docs/installation) and run:

```sh
task install
```

The plugin is placed in the correct local plugins directory for your operating system automatically.

## Development

```sh
task build          # compile the provider
task lint           # run golangci-lint
task test           # run acceptance tests (Docker required)
task generate-docs  # regenerate docs/ from templates/ and schema
```

Acceptance tests run against real MinIO instances via Docker Compose:

```sh
docker compose run --rm test

# Run a subset by name:
TEST_PATTERN=TestAccMinioS3Bucket_basic docker compose run --rm test

# Build the MinIO servers from another release. This rebuilds the image for
# every MinIO service at once:
MINIO_VERSION=RELEASE.2025-10-15T17-29-55Z task test
```

The MinIO servers and the `mc` client are built from source through the Go
module proxy, in `testdata/minio/Dockerfile`. MinIO stopped serving its images
to anonymous clients, first on Docker Hub and then on `quay.io`, and GitHub
Actions runners are anonymous clients. `MINIO_VERSION` and `MC_VERSION` pick
the release tags.

Full setup, project layout, and the MinIO consoles used during testing are covered in [CONTRIBUTING.md](./.github/CONTRIBUTING.md).

## Community & support

| What | Where |
|--|--|
| Documentation | [Terraform Registry](https://registry.terraform.io/providers/aminueza/minio/latest/docs) |
| Issues | [Report a bug or request a feature](https://github.com/aminueza/terraform-provider-minio/issues) |
| Discussions | [Ask questions and share ideas](https://github.com/aminueza/terraform-provider-minio/discussions) |
| Security | [Report a vulnerability](./.github/SECURITY.md) |

## Contributing

Contributions are welcome, from bug reports and feature requests to documentation and new resources. Start with [CONTRIBUTING.md](./.github/CONTRIBUTING.md) for the development setup and conventions, and see [GOVERNANCE.md](./.github/GOVERNANCE.md) for how decisions are made.

## License

Versions from v2.0.0 onward are distributed under the GNU AGPL-3.0 license. You are free to use, modify, and self-host the provider; if you distribute a modified version or offer it as a network service, you must make your source available under the same license.

See [LICENSE](./LICENSE) for the full text.

## Acknowledgments

- Every [contributor](https://github.com/aminueza/terraform-provider-minio/graphs/contributors) who has shaped this project.
- Built with the [Terraform Plugin SDKv2](https://developer.hashicorp.com/terraform/plugin/sdkv2) and [Terraform Plugin Framework](https://developer.hashicorp.com/terraform/plugin/framework) (combined via `tf6muxserver`).
- Powered by [MinIO](https://min.io) high-performance object storage.
