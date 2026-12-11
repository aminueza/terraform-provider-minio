package minio

import (
	"bytes"
	"context"
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/acctest"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/minio/minio-go/v7"
)

func TestAccMinioS3AbortIncompleteUploadsAction_basic(t *testing.T) {
	bucket := "tfacc-abort-" + acctest.RandString(8)
	keys := []string{"a.bin", "logs/b.bin"}

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			testAccPreCheck(t)
			testAccRequireTerraform(t, 1, 14)
		},
		ProtoV6ProviderFactories: testAccMuxProviderFactories(),
		CheckDestroy: func(*terraform.State) error {
			return testAccClient().S3Client.RemoveBucket(context.Background(), bucket)
		},
		Steps: []resource.TestStep{
			{
				PreConfig: func() {
					if err := testAccStartMultipartUploads(bucket, keys...); err != nil {
						t.Fatal(err)
					}
					uploads, err := testAccListMultipartUploads(bucket)
					if err != nil || len(uploads) != len(keys) {
						t.Fatalf("incomplete uploads before the action = %v (err=%v), want %v", uploads, err, keys)
					}
				},
				Config: fmt.Sprintf(`
action "minio_s3_abort_incomplete_uploads" "cleanup" {
  config {
    bucket = %[1]q
  }
}

resource "terraform_data" "cleanup" {
  input = %[1]q

  lifecycle {
    action_trigger {
      events  = [after_create]
      actions = [action.minio_s3_abort_incomplete_uploads.cleanup]
    }
  }
}
`, bucket),
				Check: func(*terraform.State) error {
					uploads, err := testAccListMultipartUploads(bucket)
					if err != nil {
						return err
					}
					if len(uploads) != 0 {
						return fmt.Errorf("incomplete uploads after the action = %v, want none", uploads)
					}
					return nil
				},
			},
		},
	})
}

func TestAccMinioS3AbortIncompleteUploadsAction_missingBucket(t *testing.T) {
	bucket := "tfacc-abort-missing-" + acctest.RandString(8)

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			testAccPreCheck(t)
			testAccRequireTerraform(t, 1, 14)
		},
		ProtoV6ProviderFactories: testAccMuxProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
action "minio_s3_abort_incomplete_uploads" "cleanup" {
  config {
    bucket = %[1]q
  }
}

resource "terraform_data" "cleanup" {
  input = %[1]q

  lifecycle {
    action_trigger {
      events  = [after_create]
      actions = [action.minio_s3_abort_incomplete_uploads.cleanup]
    }
  }
}
`, bucket),
				ExpectError: regexp.MustCompile(`(?s)Aborting incomplete uploads.*The specified bucket does not exist`),
			},
		},
	})
}

func testAccStartMultipartUploads(bucket string, keys ...string) error {
	ctx := context.Background()
	client := testAccClient().S3Client
	if err := client.MakeBucket(ctx, bucket, minio.MakeBucketOptions{}); err != nil {
		return fmt.Errorf("creating bucket %s: %w", bucket, err)
	}
	core := minio.Core{Client: client}
	part := []byte("incomplete upload part")
	for _, key := range keys {
		uploadID, err := core.NewMultipartUpload(ctx, bucket, key, minio.PutObjectOptions{})
		if err != nil {
			return fmt.Errorf("starting multipart upload %s/%s: %w", bucket, key, err)
		}
		if _, err := core.PutObjectPart(ctx, bucket, key, uploadID, 1, bytes.NewReader(part), int64(len(part)), minio.PutObjectPartOptions{}); err != nil {
			return fmt.Errorf("uploading a part of %s/%s: %w", bucket, key, err)
		}
	}
	return nil
}

func testAccListMultipartUploads(bucket string) ([]string, error) {
	core := minio.Core{Client: testAccClient().S3Client}
	result, err := core.ListMultipartUploads(context.Background(), bucket, "", "", "", "", 1000)
	if err != nil {
		return nil, fmt.Errorf("listing multipart uploads in %s: %w", bucket, err)
	}
	keys := make([]string, 0, len(result.Uploads))
	for _, upload := range result.Uploads {
		keys = append(keys, upload.Key)
	}
	return keys, nil
}
