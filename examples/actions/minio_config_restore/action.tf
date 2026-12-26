data "minio_config_history" "recent" {
  limit = 10
}

# terraform apply -invoke=action.minio_config_restore.restore
action "minio_config_restore" "restore" {
  config {
    restore_id = data.minio_config_history.recent.entries[0].restore_id
  }
}
