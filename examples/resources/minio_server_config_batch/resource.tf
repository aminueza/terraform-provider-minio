resource "minio_server_config_batch" "main" {
  replication_workers_wait = "100ms"
  keyrotation_workers_wait = "0ms"
  expiration_workers_wait  = "1s"
}
