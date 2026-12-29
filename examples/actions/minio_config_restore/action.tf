variable "restore_id" {
  type        = string
  description = "Pick the entry from before the change you want to undo."
}

# MinIO saves the restored configuration without applying it, so restart the
# server after the restore:
#   terraform apply -invoke=action.minio_config_restore.restore
#   terraform apply -invoke=action.minio_service_restart.apply
action "minio_config_restore" "restore" {
  config {
    restore_id = var.restore_id
    timeout    = "5m"
  }
}

action "minio_service_restart" "apply" {
  config {
    timeout = "5m"
  }
}
