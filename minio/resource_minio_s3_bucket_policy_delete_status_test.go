package minio

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

// Ceph RADOS Gateway answers DELETE ?policy with 200 OK and an empty body,
// where AWS and MinIO answer 204. minio-go accepts only 204 and returns the
// 200 as an error, so the provider has to treat it as a successful delete.
// See issue #1503.
func TestPolicyRemovalAcceptsSuccessStatus(t *testing.T) {
	removals := []struct {
		name   string
		remove func(t *testing.T, meta *S3MinioClient) diag.Diagnostics
	}{
		{
			name: "minio_s3_bucket private acl",
			remove: func(t *testing.T, meta *S3MinioClient) diag.Diagnostics {
				return removeBucketPolicy(context.Background(), &S3MinioBucket{MinioClient: meta.S3Client, MinioBucket: "test-bucket"})
			},
		},
		{
			name: "minio_s3_bucket_policy delete",
			remove: func(t *testing.T, meta *S3MinioClient) diag.Diagnostics {
				d := schema.TestResourceDataRaw(t, resourceMinioBucketPolicy().Schema, map[string]interface{}{"bucket": "test-bucket"})
				d.SetId("test-bucket")
				return minioDeleteBucketPolicy(context.Background(), d, meta)
			},
		},
		{
			name: "minio_s3_bucket_anonymous_access delete",
			remove: func(t *testing.T, meta *S3MinioClient) diag.Diagnostics {
				d := schema.TestResourceDataRaw(t, resourceMinioS3BucketAnonymousAccess().Schema, map[string]interface{}{"bucket": "test-bucket"})
				return deleteAnonymousBucketPolicy(context.Background(), d, meta, "test-bucket")
			},
		},
	}

	answers := []struct {
		name    string
		status  int
		body    string
		wantErr bool
	}{
		{name: "200 with an empty body, as Ceph RGW answers", status: http.StatusOK},
		{name: "204, as AWS and MinIO answer", status: http.StatusNoContent},
		{
			name:    "403 access denied still fails",
			status:  http.StatusForbidden,
			body:    `<?xml version="1.0" encoding="UTF-8"?><Error><Code>AccessDenied</Code><Message>Access Denied.</Message></Error>`,
			wantErr: true,
		},
		{
			name:    "400 invalid request still fails",
			status:  http.StatusBadRequest,
			body:    `<?xml version="1.0" encoding="UTF-8"?><Error><Code>InvalidRequest</Code><Message>The request is not valid.</Message></Error>`,
			wantErr: true,
		},
	}

	for _, rm := range removals {
		for _, ans := range answers {
			t.Run(rm.name+"/"+ans.name, func(t *testing.T) {
				var deletes int
				client := lifecycleStubClient(t, func(w http.ResponseWriter, r *http.Request) {
					if _, ok := r.URL.Query()["policy"]; !ok || r.Method != http.MethodDelete {
						w.WriteHeader(http.StatusOK)
						return
					}
					deletes++
					if ans.body != "" {
						w.Header().Set("Content-Type", "application/xml")
					}
					w.WriteHeader(ans.status)
					_, _ = fmt.Fprint(w, ans.body)
				})

				diags := rm.remove(t, &S3MinioClient{S3Client: client})
				if deletes == 0 {
					t.Fatal("no DELETE ?policy request was sent")
				}
				if diags.HasError() != ans.wantErr {
					t.Fatalf("error = %v, want error: %v", diags, ans.wantErr)
				}
				if ans.wantErr && !strings.Contains(fmt.Sprint(diags), "policy") {
					t.Errorf("error %v does not mention the policy", diags)
				}
			})
		}
	}
}
