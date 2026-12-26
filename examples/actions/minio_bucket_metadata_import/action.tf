data "minio_bucket_metadata_export" "example" {
  bucket = "my-bucket"
}

# Import the export back into the bucket named in the zip.
# terraform apply -invoke=action.minio_bucket_metadata_import.restore
action "minio_bucket_metadata_import" "restore" {
  config {
    bucket   = "my-bucket"
    metadata = data.minio_bucket_metadata_export.example.metadata
  }
}
