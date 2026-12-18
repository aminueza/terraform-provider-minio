list "minio_s3_bucket" "team" {
  provider         = minio
  include_resource = true

  config {
    prefix = "team-"
  }
}
