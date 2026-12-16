# Lambda function that transforms objects on GetObject requests made with
# lambdaArn=arn:minio:s3-object-lambda::transform:webhook
resource "minio_lambda_webhook" "transform" {
  name       = "transform"
  endpoint   = "https://lambda.example.com/transform"
  auth_token = var.lambda_token
  comment    = "Object transformation function"
}

# mTLS-authenticated function; the paths are on the MinIO server
resource "minio_lambda_webhook" "redact" {
  name        = "redact"
  endpoint    = "https://redact.example.com/"
  client_cert = "/etc/minio/certs/lambda-client.crt"
  client_key  = "/etc/minio/certs/lambda-client.key"
}
