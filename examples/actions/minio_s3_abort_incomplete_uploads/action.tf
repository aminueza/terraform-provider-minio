# Run it on demand:
#   terraform apply -invoke=action.minio_s3_abort_incomplete_uploads.uploads
action "minio_s3_abort_incomplete_uploads" "uploads" {
  config {
    bucket = "uploads"
    prefix = "tmp/"
  }
}
