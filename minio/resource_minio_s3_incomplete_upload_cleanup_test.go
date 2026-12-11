package minio

import (
	"bytes"
	"context"
	"fmt"
	"regexp"
	"slices"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/acctest"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	minio "github.com/minio/minio-go/v7"
)

func TestAccMinioS3IncompleteUploadCleanup_basic(t *testing.T) {
	bucketName := acctest.RandomWithPrefix("tf-acc-test")
	resourceName := "minio_s3_incomplete_upload_cleanup.test"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckMinioS3IncompleteUploadCleanupDestroy,
		Steps: []resource.TestStep{
			{
				Config: testAccIncompleteUploadCleanupConfig_basic(bucketName),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "bucket", bucketName),
					resource.TestCheckResourceAttr(resourceName, "prefix", ""),
				),
			},
			{
				ResourceName: resourceName,
				ImportState:  true,
				ExpectError:  regexp.MustCompile(`doesn't support import`),
			},
		},
	})
}

func TestAccMinioS3IncompleteUploadCleanup_withPrefix(t *testing.T) {
	bucketName := acctest.RandomWithPrefix("tf-acc-test")
	resourceName := "minio_s3_incomplete_upload_cleanup.test"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckMinioS3IncompleteUploadCleanupDestroy,
		Steps: []resource.TestStep{
			{
				Config: testAccIncompleteUploadCleanupConfig_withPrefix(bucketName, "uploads/"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "bucket", bucketName),
					resource.TestCheckResourceAttr(resourceName, "prefix", "uploads/"),
				),
			},
		},
	})
}

func TestAccMinioS3IncompleteUploadCleanup_update(t *testing.T) {
	bucketName := acctest.RandomWithPrefix("tf-acc-test")
	resourceName := "minio_s3_incomplete_upload_cleanup.test"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckMinioS3IncompleteUploadCleanupDestroy,
		Steps: []resource.TestStep{
			{
				Config: testAccIncompleteUploadCleanupConfig_basic(bucketName),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "bucket", bucketName),
					resource.TestCheckResourceAttr(resourceName, "prefix", ""),
				),
			},
			{
				Config: testAccIncompleteUploadCleanupConfig_withPrefix(bucketName, "data/"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "bucket", bucketName),
					resource.TestCheckResourceAttr(resourceName, "prefix", "data/"),
				),
			},
		},
	})
}

func testAccCheckMinioS3IncompleteUploadCleanupDestroy(_ *terraform.State) error {
	// This resource is stateless: Delete only removes Terraform state; no API
	// resource is created, so there is nothing to verify against the API.
	return nil
}

func testAccIncompleteUploadCleanupConfig_basic(bucketName string) string {
	return fmt.Sprintf(`
resource "minio_s3_bucket" "test" {
  bucket = %[1]q
}

resource "minio_s3_incomplete_upload_cleanup" "test" {
  bucket = minio_s3_bucket.test.bucket
}
`, bucketName)
}

func testAccIncompleteUploadCleanupConfig_withPrefix(bucketName, prefix string) string {
	return fmt.Sprintf(`
resource "minio_s3_bucket" "test" {
  bucket = %[1]q
}

resource "minio_s3_incomplete_upload_cleanup" "test" {
  bucket = minio_s3_bucket.test.bucket
  prefix = %[2]q
}
`, bucketName, prefix)
}

func TestAccMinioS3IncompleteUploadCleanup_withTriggers(t *testing.T) {
	bucketName := acctest.RandomWithPrefix("tf-acc-test")
	resourceName := "minio_s3_incomplete_upload_cleanup.test"

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckMinioS3IncompleteUploadCleanupDestroy,
		Steps: []resource.TestStep{
			{
				Config: testAccIncompleteUploadCleanupConfig_withTriggers(bucketName, "run1"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "bucket", bucketName),
					resource.TestCheckResourceAttr(resourceName, "triggers.run", "run1"),
				),
			},
			{
				Config: testAccIncompleteUploadCleanupConfig_withTriggers(bucketName, "run2"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr(resourceName, "bucket", bucketName),
					resource.TestCheckResourceAttr(resourceName, "triggers.run", "run2"),
				),
			},
		},
	})
}

func testAccIncompleteUploadCleanupConfig_withTriggers(bucketName, triggerVal string) string {
	return fmt.Sprintf(`
resource "minio_s3_bucket" "test" {
  bucket = %[1]q
}

resource "minio_s3_incomplete_upload_cleanup" "test" {
  bucket = minio_s3_bucket.test.bucket
  triggers = {
    run = %[2]q
  }
}
`, bucketName, triggerVal)
}

func TestResourceMinioS3IncompleteUploadCleanupImporterRemoved(t *testing.T) {
	if res := resourceMinioS3IncompleteUploadCleanup(); res.Importer != nil {
		t.Fatalf("resourceMinioS3IncompleteUploadCleanup().Importer = %+v, want nil (stateless cleanup triggers are not recoverable via import)", res.Importer)
	}
}

// The resource is documented to abort the bucket's incomplete multipart
// uploads, only those under prefix when one is set. The test leaves one upload
// inside and one outside the prefix and reads the server after each apply. The
// server is read with ListMultipartUploads, not the ListIncompleteUploads call
// the resource itself uses. See issue #1511.
func TestAccMinioS3IncompleteUploadCleanup_abortsUploads(t *testing.T) {
	bucketName := acctest.RandomWithPrefix("tf-acc-test")
	bucketOnly := fmt.Sprintf(`
resource "minio_s3_bucket" "test" {
  bucket = %q
}
`, bucketName)

	resource.ParallelTest(t, resource.TestCase{
		PreCheck:          func() { testAccPreCheck(t) },
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckMinioS3BucketDestroy,
		Steps: []resource.TestStep{
			{
				Config: bucketOnly,
				Check: resource.ComposeTestCheckFunc(
					testAccStartIncompleteUploads(bucketName, "logs/a.log", "data/b.bin"),
					testAccCheckIncompleteUploads(bucketName, "data/b.bin", "logs/a.log"),
				),
			},
			{
				Config: testAccIncompleteUploadCleanupConfig_withPrefix(bucketName, "logs/"),
				Check:  testAccCheckIncompleteUploads(bucketName, "data/b.bin"),
			},
			{
				Config: testAccIncompleteUploadCleanupConfig_basic(bucketName),
				Check:  testAccCheckIncompleteUploads(bucketName),
			},
		},
	})
}

func testAccStartIncompleteUploads(bucket string, keys ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		ctx := context.Background()
		core := minio.Core{Client: testAccClient().S3Client}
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
}

func testAccCheckIncompleteUploads(bucket string, wantKeys ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		core := minio.Core{Client: testAccClient().S3Client}
		result, err := core.ListMultipartUploads(context.Background(), bucket, "", "", "", "", 1000)
		if err != nil {
			return fmt.Errorf("listing multipart uploads in %s: %w", bucket, err)
		}
		got := make([]string, 0, len(result.Uploads))
		for _, upload := range result.Uploads {
			got = append(got, upload.Key)
		}
		slices.Sort(got)
		want := slices.Clone(wantKeys)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			return fmt.Errorf("incomplete uploads in %s = %v, want %v", bucket, got, want)
		}
		return nil
	}
}
