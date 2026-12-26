data "minio_config_history" "recent" {
  # The server applies this limit before sorting by time.
  limit = 1000000
}

# Select the newest entry after listing the full history.
# terraform apply -invoke=action.minio_config_restore.restore
action "minio_config_restore" "restore" {
  config {
    restore_id = data.minio_config_history.recent.entries[length(data.minio_config_history.recent.entries) - 1].restore_id
    timeout    = "5m"
  }
}
