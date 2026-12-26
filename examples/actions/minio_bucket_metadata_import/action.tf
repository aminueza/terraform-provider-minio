# Save an export as my-bucket-metadata.zip before invoking this action.
# terraform apply -invoke=action.minio_bucket_metadata_import.restore
action "minio_bucket_metadata_import" "restore" {
  config {
    bucket   = "my-bucket"
    metadata = filebase64("my-bucket-metadata.zip")
    timeout  = "5m"
  }
}
