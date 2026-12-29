# Resume S3 API calls after a freeze. Each unfreeze releases one reference.
# terraform apply -invoke=action.minio_service_unfreeze.unfreeze
action "minio_service_unfreeze" "unfreeze" {
  config {
    timeout = "5m"
  }
}
