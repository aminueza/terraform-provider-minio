# Deletes the objects under temp/ that are older than 30 days. The YAML follows
# MinIO's batch job format: generate a template with
# `mc batch generate ALIAS expire`, or with the minio_batch_job_template data
# source.
resource "minio_batch_job" "expire" {
  job_type        = "expire"
  wait_for_status = "completed"
  job_yaml        = <<-EOT
    expire:
      apiVersion: v1
      bucket: my-bucket
      prefix: temp/
      rules:
        - type: object
          olderThan: 720h
  EOT
}
