# Start MinIO out-of-band before running Terraform again.
# terraform apply -invoke=action.minio_service_stop.stop
action "minio_service_stop" "stop" {
  config {
    timeout = "5m"
  }
}
