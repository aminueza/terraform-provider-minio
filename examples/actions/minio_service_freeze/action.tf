# Suspend all incoming S3 API calls. Each freeze needs one unfreeze.
# terraform apply -invoke=action.minio_service_freeze.freeze
action "minio_service_freeze" "freeze" {
  config {
    timeout = "5m"
  }
}
