list "minio_iam_service_account" "ci" {
  provider         = minio
  include_resource = true

  config {
    user = "ci"
  }
}
