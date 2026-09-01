terraform {
  required_providers {
    ydbcp = {
      source = "ydb-platform/ydbcp"
    }
  }
}

provider "ydbcp" {
  # host:port of the YDBCP gRPC API; or set YDBCP_ENDPOINT
  endpoint = "ydbcp.example.com:443"
  # token is read from NEBIUS_IAM_TOKEN (or YDBCP_TOKEN) when not set here
}
