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
	"github.com/minio/minio-go/v7"
)

// An expire job runs on a single cluster, so it covers the resource in CI. A
// replicate job needs a second cluster and stays in
// TestAccMinioBatchJob_replicate. See issue #1524.
func TestAccMinioBatchJob_expire(t *testing.T) {
	bucket := "tfacc-batch-" + acctest.RandString(8)
	var jobID string

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			testAccPreCheck(t)
			testAccCreateBatchJobBucket(t, bucket, "old/a.txt", "old/b.txt", "keep/c.txt")
		},
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckBatchJobsGone(&jobID),
		Steps: []resource.TestStep{
			{
				Config: testAccMinioBatchJobExpireConfig(bucket, "old/"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("minio_batch_job.expire", "job_type", "expire"),
					resource.TestCheckResourceAttr("minio_batch_job.expire", "status", "completed"),
					resource.TestCheckResourceAttrPair("minio_batch_job.expire", "job_id", "minio_batch_job.expire", "id"),
					testAccCaptureBatchJobID("minio_batch_job.expire", &jobID),
					testAccCheckBucketObjects(bucket, "keep/c.txt"),
				),
			},
		},
	})
}

// job_yaml is ForceNew: a changed definition submits a new job, which runs
// against the new prefix.
func TestAccMinioBatchJob_update(t *testing.T) {
	bucket := "tfacc-batch-" + acctest.RandString(8)
	var firstID, secondID string

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			testAccPreCheck(t)
			testAccCreateBatchJobBucket(t, bucket, "old/a.txt", "keep/c.txt", "tmp/d.txt")
		},
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckBatchJobsGone(&firstID, &secondID),
		Steps: []resource.TestStep{
			{
				Config: testAccMinioBatchJobExpireConfig(bucket, "old/"),
				Check: resource.ComposeTestCheckFunc(
					testAccCaptureBatchJobID("minio_batch_job.expire", &firstID),
					testAccCheckBucketObjects(bucket, "keep/c.txt", "tmp/d.txt"),
				),
			},
			{
				Config: testAccMinioBatchJobExpireConfig(bucket, "tmp/"),
				Check: resource.ComposeTestCheckFunc(
					testAccCaptureBatchJobID("minio_batch_job.expire", &secondID),
					resource.TestCheckResourceAttr("minio_batch_job.expire", "status", "completed"),
					func(*terraform.State) error {
						if secondID == firstID {
							return fmt.Errorf("job_id is still %s after job_yaml changed, want a new job", firstID)
						}
						return nil
					},
					testAccCheckBucketObjects(bucket, "keep/c.txt"),
				),
			},
		},
	})
}

// A job cancelled outside Terraform must leave the state and plan a new job,
// not fail the refresh. MinIO answers XMinioAdminNoSuchJob for it.
func TestAccMinioBatchJob_cancelledOutsideTerraform(t *testing.T) {
	bucket := "tfacc-batch-" + acctest.RandString(8)
	var jobID string

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			testAccPreCheck(t)
			testAccCreateBatchJobBucket(t, bucket, "old/a.txt")
		},
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckBatchJobsGone(&jobID),
		Steps: []resource.TestStep{
			{
				Config: testAccMinioBatchJobExpireConfig(bucket, "old/"),
				Check:  testAccCaptureBatchJobID("minio_batch_job.expire", &jobID),
			},
			{
				PreConfig: func() {
					if err := testAccClient().S3Admin.CancelBatchJob(context.Background(), jobID); err != nil {
						t.Fatalf("cancelling batch job %s outside Terraform: %v", jobID, err)
					}
				},
				Config:             testAccMinioBatchJobExpireConfig(bucket, "old/"),
				PlanOnly:           true,
				ExpectNonEmptyPlan: true,
			},
		},
	})
}

// Without wait_for_status the provider reads the job right after submitting
// it, before MinIO has a status for it. That read must report the job as
// started instead of failing the create.
func TestAccMinioBatchJob_withoutWait(t *testing.T) {
	bucket := "tfacc-batch-" + acctest.RandString(8)
	var jobID string

	resource.ParallelTest(t, resource.TestCase{
		PreCheck: func() {
			testAccPreCheck(t)
			testAccCreateBatchJobBucket(t, bucket, "old/a.txt")
		},
		ProviderFactories: testAccProviders,
		CheckDestroy:      testAccCheckBatchJobsGone(&jobID),
		Steps: []resource.TestStep{
			{
				Config: testAccMinioBatchJobExpireConfigWait(bucket, "old/", ""),
				Check: resource.ComposeTestCheckFunc(
					testAccCaptureBatchJobID("minio_batch_job.expire", &jobID),
					resource.TestCheckNoResourceAttr("minio_batch_job.expire", "wait_for_status"),
					resource.TestMatchResourceAttr("minio_batch_job.expire", "status", regexp.MustCompile(`^(started|completed)$`)),
				),
			},
		},
	})
}

func TestAccMinioBatchJob_replicate(t *testing.T) {
	t.Skip("a replicate batch job needs a second MinIO cluster as its target, which the shared CI fixture does not have; TestAccMinioBatchJob_expire covers the resource on a single cluster")
}

func testAccMinioBatchJobExpireConfig(bucket, prefix string) string {
	return testAccMinioBatchJobExpireConfigWait(bucket, prefix, "completed")
}

// testAccMinioBatchJobExpireConfigWait leaves wait_for_status out when
// waitFor is empty.
func testAccMinioBatchJobExpireConfigWait(bucket, prefix, waitFor string) string {
	wait := ""
	if waitFor != "" {
		wait = fmt.Sprintf("  wait_for_status = %q\n", waitFor)
	}
	return fmt.Sprintf(`
resource "minio_batch_job" "expire" {
  job_type = "expire"
%s  job_yaml = <<-EOT
    expire:
      apiVersion: v1
      bucket: %s
      prefix: %s
      rules:
        - type: object
  EOT
}
`, wait, bucket, prefix)
}

// testAccCreateBatchJobBucket creates the bucket and objects outside
// Terraform: an expire job deletes objects, which would leave minio_s3_object
// resources planning to recreate them.
func testAccCreateBatchJobBucket(t *testing.T, bucket string, keys ...string) {
	t.Helper()
	ctx := context.Background()
	client := testAccClient().S3Client
	if err := client.MakeBucket(ctx, bucket, minio.MakeBucketOptions{}); err != nil {
		t.Fatalf("creating bucket %s: %v", bucket, err)
	}
	t.Cleanup(func() {
		for obj := range client.ListObjects(ctx, bucket, minio.ListObjectsOptions{Recursive: true}) {
			if obj.Err == nil {
				_ = client.RemoveObject(ctx, bucket, obj.Key, minio.RemoveObjectOptions{})
			}
		}
		_ = client.RemoveBucket(ctx, bucket)
	})
	for _, key := range keys {
		body := []byte("batch job test object")
		if _, err := client.PutObject(ctx, bucket, key, bytes.NewReader(body), int64(len(body)), minio.PutObjectOptions{}); err != nil {
			t.Fatalf("uploading %s/%s: %v", bucket, key, err)
		}
	}
}

func testAccCheckBucketObjects(bucket string, wantKeys ...string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		var got []string
		for obj := range testAccClient().S3Client.ListObjects(context.Background(), bucket, minio.ListObjectsOptions{Recursive: true}) {
			if obj.Err != nil {
				return fmt.Errorf("listing objects in %s: %w", bucket, obj.Err)
			}
			got = append(got, obj.Key)
		}
		slices.Sort(got)
		want := slices.Clone(wantKeys)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			return fmt.Errorf("objects in %s = %v, want %v", bucket, got, want)
		}
		return nil
	}
}

func testAccCaptureBatchJobID(name string, id *string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[name]
		if !ok || rs.Primary.ID == "" {
			return fmt.Errorf("%s has no ID in state", name)
		}
		*id = rs.Primary.ID
		return nil
	}
}

func testAccCheckBatchJobsGone(ids ...*string) resource.TestCheckFunc {
	return func(*terraform.State) error {
		for _, id := range ids {
			if *id == "" {
				continue
			}
			_, err := testAccClient().S3Admin.DescribeBatchJob(context.Background(), *id)
			if err == nil {
				return fmt.Errorf("batch job %s still exists after destroy", *id)
			}
			if !isBatchJobNotFoundError(err) {
				return fmt.Errorf("checking batch job %s was cancelled: %w", *id, err)
			}
		}
		return nil
	}
}
