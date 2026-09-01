# Terraform Provider for YDBCP

Manage [YDBCP](https://github.com/ydb-platform/ydbcp) (YDB Control Plane) backup
schedules with Terraform.

## Usage

```hcl
terraform {
  required_providers {
    ydbcp = {
      source = "ydb-platform/ydbcp"
    }
  }
}

provider "ydbcp" {
  endpoint = "ydbcp.example.com:443" # or YDBCP_ENDPOINT
  # token from NEBIUS_IAM_TOKEN / YDBCP_TOKEN env, or the "token" attribute
}
```

On Nebius, obtain a token with `nebius iam get-access-token` and export it as
`NEBIUS_IAM_TOKEN`. The calling principal needs `ydb.databases.backup` (manage
schedules), `ydb.databases.get` / `ydb.databases.list` (read), and
`ydb.tables.create` (restore) in the target project.

## Development

```sh
make build       # compile
make test        # unit tests
make testacc     # acceptance tests (needs a running ydbcp, TF_ACC=1)
```

The ydbcp API stubs come from the `github.com/ydb-platform/ydbcp/pkg/proto`
module, versioned by `pkg/proto/v*` tags in the ydbcp repo.

Releases are cut by tagging `vX.Y.Z`; the release workflow builds, signs, and
publishes artifacts that the Terraform Registry ingests.
