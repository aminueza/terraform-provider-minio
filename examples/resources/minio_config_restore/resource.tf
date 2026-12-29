variable "restore_id" {
  type        = string
  description = "The restore_id of an entry listed by the minio_config_history data source."
}

resource "minio_config_restore" "rollback" {
  restore_id = var.restore_id
}
