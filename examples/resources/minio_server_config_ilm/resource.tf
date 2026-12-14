resource "minio_server_config_ilm" "main" {
  transition_workers = 50
  expiration_workers = 200
}
