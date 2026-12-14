# Authenticate AssumeRoleWithCustomToken requests with an external service
resource "minio_iam_idp_plugin" "default" {
  url         = "https://idp-plugin.example.com/authenticate"
  auth_token  = "Bearer ${var.plugin_token}"
  role_policy = "readonly"
  role_id     = "custom-idp"
  comment     = "Managed by Terraform"
}
