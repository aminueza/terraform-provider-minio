# A new notification target only takes effect after MinIO restarts. The
# action_trigger runs the restart after the target is created.
resource "minio_notify_webhook" "events" {
  name     = "events"
  endpoint = "https://events.example.com/minio"

  lifecycle {
    action_trigger {
      events  = [after_create]
      actions = [action.minio_service_restart.apply]
    }
  }
}

action "minio_service_restart" "apply" {
  config {
    timeout = "5m"
  }
}
