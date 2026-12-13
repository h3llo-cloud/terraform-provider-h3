---
page_title: "Provider: h3llo cloud (h3)"
description: |-
  Manage h3llo cloud infrastructure: virtual machines, disks, snapshots and backups, VPC networks and public IPs, security groups, DNS, load balancers, managed Kubernetes, managed databases, S3 buckets and SSH keys.
---

# h3llo cloud Provider

The `h3` provider manages [h3llo cloud](https://h3llo.cloud) infrastructure as code: virtual machines, disks, snapshots and
backups, VPC networks and Elastic IPs, managed PostgreSQL/MariaDB, S3 buckets and SSH keys. It works with Terraform ≥ 1.5
and OpenTofu.

## Example Usage

```terraform
terraform {
  required_providers {
    h3 = {
      source  = "h3llo-cloud/h3"
      version = "~> 0.3"
    }
  }
}

# Credentials come from the environment:
#   export H3_KEY_ID="<api key id>"
#   export H3_SECRET_KEY="<api key secret>"
#   export H3_PROJECT_ID="<project uuid>"   # default project of all resources
# api_endpoint defaults to https://api.h3llo.cloud (or H3_API_ENDPOINT).
provider "h3" {}
```

## Authentication

Create an API key in the h3llo cloud console. The key has an ID and a secret; requests are signed with
HMAC-SHA256, the secret never leaves your machine. Pass them through the environment rather than the configuration:

```shell
export H3_KEY_ID="<api key id>"
export H3_SECRET_KEY="<api key secret>"
```

| Argument | Environment variable | Default |
|---|---|---|
| `api_endpoint` | `H3_API_ENDPOINT` | `https://api.h3llo.cloud` |
| `key_id` | `H3_KEY_ID` | — |
| `secret_key` | `H3_SECRET_KEY` | — |
| `timeout` | `H3_TIMEOUT` | `30` (seconds per HTTP request) |
| `max_retries` | `H3_MAX_RETRIES` | `3` (`0` disables retries) |
| `project_id` | `H3_PROJECT_ID` | — (default project of resources and data sources) |

Every request carries a fresh random `X-H3-Nonce` that is part of the signature, so identical requests sent within
one second (for example KMS encryption in a loop) are not rejected as replays (`REQUEST_REPLAYED`). Set
`H3_SIGN_NONCE=off` to sign without it on an API that does not accept the header yet.

## CI without stored keys (OIDC federation)

A CI job can work without `key_id`/`secret_key`: the provider exchanges the job's OIDC token for a session key of a
service account (15–60 minutes) and refreshes it 5 minutes before it expires. Trust is set up in the project
(IAM → CI federation: a provider for your GitLab/GitHub and a binding «token conditions → service account»); write
access is allowed only from protected branches or environments.

```hcl
provider "h3" {
  oidc {
    service_account = "sa-…" # or H3_SERVICE_ACCOUNT
    # token_env  = "H3_OIDC_TOKEN"         # default
    # token_file = "/var/run/secrets/h3/token"
    # ttl        = 3600
  }
}
```

```yaml
# .gitlab-ci.yml
apply:
  id_tokens:
    H3_OIDC_TOKEN:
      aud: https://api.h3llo.cloud/iam/federation/fp-…   # audience of the provider
  rules: [{ if: $CI_COMMIT_REF_PROTECTED == "true" }]
  script: [tofu init, tofu apply -auto-approve]
```

Without the block the same happens when `H3_OIDC_TOKEN` or `H3_OIDC_TOKEN_FILE` is set and no key is. An explicit key
always wins. The project of the service account becomes the default `project_id`.

## Projects

Every object belongs to a project. Set the default project once with `project_id` (or `H3_PROJECT_ID`) and omit
`project_id` on resources; set it on a resource to place that resource in another project. The API key must list the
project. Changing the default later does not move existing resources: they keep the project recorded in state.

## Resource names

Names follow `h3_<object>` (`h3_vm`, `h3_vpc`, `h3_network`, `h3_eip`) or `h3_<service>_<object>` (`h3_dns_zone`,
`h3_security_group_rule`). Version 0.3 renamed `h3_ovn_vpc`, `h3_ovn_network` and `h3_ovn_eip`; the old names are
deprecated aliases until 1.0. See [Upgrading to 0.3](guides/migration-0.3) to move state without recreating anything.

## Service availability

All resources use the public API `https://api.h3llo.cloud` with an API key. VMs, disks, snapshots, backups, VPC
networks, EIPs, security groups, databases, S3, DNS (`h3_dns_*`), Kubernetes (`h3_k8s_*`) and load balancers
(`h3_lb`) are available; `h3_ssh_key` is being restored (create keys in the console and use their ids in
`h3_vm.ssh_key_ids`). Service accounts and the IAM audit (`h3_service_account*`, `h3_service_accounts`,
`h3_iam_audit_events`) are pending: h3iam does not accept API keys yet. The provider needs no new release when
they are enabled.

## Retries and rate limits

Reads and deletes are retried on network errors, 429 and 5xx. Creates are retried only when the API reports it did not
process the request (429, 502, 503, 504) and honor `Retry-After`; a timeout during a create is reported, not retried, so
it never produces a duplicate VM or database. Re-run `terraform apply` after checking the console.

## Import

Every resource can be imported; the page of each resource lists the ID format. Terraform ≥ 1.5 and OpenTofu also accept
`import {}` blocks.

<!-- schema generated by tfplugindocs -->
## Schema

### Optional

- `api_endpoint` (String) h3llo cloud API endpoint. Default: `https://api.h3llo.cloud`. Can also be set with the `H3_API_ENDPOINT` environment variable.
- `key_id` (String, Sensitive) API key ID. Can also be set with the `H3_KEY_ID` environment variable (recommended).
- `max_retries` (Number) Retries after a failed request (default: 3, env `H3_MAX_RETRIES`; `0` disables retries). Reads and deletes are retried on network errors and 429/5xx; creates (POST) only on 429/502/503/504, honoring `Retry-After`.
- `oidc` (Block, Optional) CI federation: exchange the OIDC token of a CI job (GitLab `id_tokens`, GitHub Actions, projected Kubernetes token) for a session key of a service account (15–60 min), refreshed 5 minutes before it expires. Trust is configured in the project (IAM → CI federation). Used when no `key_id`/`secret_key` (or `H3_KEY_ID`) is set; without the block the same happens when `H3_OIDC_TOKEN` or `H3_OIDC_TOKEN_FILE` is set. (see [below for nested schema](#nestedblock--oidc))
- `project_id` (String) Default project (UUID) of resources and data sources that do not set `project_id`. Can also be set with the `H3_PROJECT_ID` environment variable. Changing it later does not move existing resources: they keep the project recorded in state.
- `secret_key` (String, Sensitive) API key secret used to sign requests (HMAC-SHA256). Can also be set with the `H3_SECRET_KEY` environment variable (recommended).
- `timeout` (Number) Timeout of a single HTTP request in seconds (default: 30, env `H3_TIMEOUT`). Waiting for resources to become ready is not limited by it.

<a id="nestedblock--oidc"></a>
### Nested Schema for `oidc`

Optional:

- `provider_id` (String) Federation provider `fp-…` (env `H3_FEDERATION_PROVIDER`). Needed only when the token has several audiences.
- `service_account` (String) Service account `sa-…` (env `H3_SERVICE_ACCOUNT`). Needed when bindings of several accounts match the token.
- `token_env` (String) Environment variable with the token. Default: `H3_OIDC_TOKEN`.
- `token_file` (String) File with the token, re-read on every exchange. Default: env `H3_OIDC_TOKEN_FILE`.
- `ttl` (Number) Session key lifetime in seconds, 900…3600 (env `H3_SESSION_TTL`; default: the maximum of the binding). A long apply refreshes the key; the CI token itself must still be valid (GitLab: job timeout).
