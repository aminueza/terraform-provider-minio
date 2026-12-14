# Decommissioning a pool moves all its data onto the other pools. Once it
# completes, remove the pool from the command line of every MinIO server and
# restart them:
#   terraform apply -invoke=action.minio_pool_decommission_start.old_pool
action "minio_pool_decommission_start" "old_pool" {
  config {
    pool                = "http://minio{1...4}/data{1...4}"
    wait_for_completion = true
    timeout             = "12h"
  }
}
