# Pass the base64 contents of a previously saved export through a variable.
variable "metadata" {
  type        = string
  sensitive   = true
  description = "Base64-encoded contents of a previously saved bucket metadata export."
}

# terraform apply -invoke=action.minio_bucket_metadata_import.restore
action "minio_bucket_metadata_import" "restore" {
  config {
    bucket   = "my-bucket"
    metadata = var.metadata
    timeout  = "5m"
  }
}
