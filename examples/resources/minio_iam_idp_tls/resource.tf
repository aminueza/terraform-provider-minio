# Verify client certificates presented to the X.509 STS API. The STS API
# itself is turned on with MINIO_IDENTITY_TLS_ENABLE=on on a TLS server.
resource "minio_iam_idp_tls" "default" {
  skip_verify = false
  comment     = "Managed by Terraform"
}
