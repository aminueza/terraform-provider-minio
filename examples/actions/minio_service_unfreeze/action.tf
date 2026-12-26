# Resume S3 API calls after a freeze.
# terraform apply -invoke=action.minio_service_unfreeze.unfreeze
action "minio_service_unfreeze" "unfreeze" {
  config {}
}
