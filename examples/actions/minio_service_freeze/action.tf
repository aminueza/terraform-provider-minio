# Suspend all incoming S3 API calls.
# terraform apply -invoke=action.minio_service_freeze.freeze
action "minio_service_freeze" "freeze" {
  config {}
}
