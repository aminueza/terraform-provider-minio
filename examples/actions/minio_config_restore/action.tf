variable "restore_id" {
  type        = string
  description = "Pick the entry from before the change you want to undo."
}

# terraform apply -invoke=action.minio_config_restore.restore
action "minio_config_restore" "restore" {
  config {
    restore_id = var.restore_id
    timeout    = "5m"
  }
}
