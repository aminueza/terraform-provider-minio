package minio

import (
	"fmt"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/acctest"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

// Other tests run batch jobs on the same server, so the checks look for this
// test's job in the list instead of comparing the whole list.
func TestAccDataSourceMinioBatchJobs_basic(t *testing.T) {
	bucket := "tfacc-batch-ds-" + acctest.RandString(8)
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
				Config: testAccMinioBatchJobExpireConfig(bucket, "old/", "completed") + `
data "minio_batch_jobs" "all" {
  depends_on = [minio_batch_job.expire]
}

data "minio_batch_jobs" "completed_expire" {
  job_type   = "expire"
  status     = "completed"
  depends_on = [minio_batch_job.expire]
}
`,
				Check: resource.ComposeTestCheckFunc(
					testAccCaptureBatchJobID("minio_batch_job.expire", &jobID),
					testAccCheckBatchJobListed("data.minio_batch_jobs.all", &jobID, true),
					testAccCheckBatchJobListed("data.minio_batch_jobs.completed_expire", &jobID, true),
				),
			},
		},
	})
}

func TestAccDataSourceMinioBatchJobs_filterByType(t *testing.T) {
	bucket := "tfacc-batch-ds-" + acctest.RandString(8)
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
				Config: testAccMinioBatchJobExpireConfig(bucket, "old/", "completed") + `
data "minio_batch_jobs" "replicate" {
  job_type   = "replicate"
  depends_on = [minio_batch_job.expire]
}

data "minio_batch_jobs" "started" {
  status     = "started"
  depends_on = [minio_batch_job.expire]
}
`,
				Check: resource.ComposeTestCheckFunc(
					testAccCaptureBatchJobID("minio_batch_job.expire", &jobID),
					testAccCheckBatchJobListed("data.minio_batch_jobs.replicate", &jobID, false),
					testAccCheckBatchJobListed("data.minio_batch_jobs.started", &jobID, false),
				),
			},
		},
	})
}

// testAccCheckBatchJobListed checks whether the data source lists the job, and
// when it does, that it reports it as a completed expire job.
func testAccCheckBatchJobListed(name string, jobID *string, want bool) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		rs, ok := s.RootModule().Resources[name]
		if !ok {
			return fmt.Errorf("%s not found in state", name)
		}
		attrs := rs.Primary.Attributes
		var count int
		if _, err := fmt.Sscan(attrs["jobs.#"], &count); err != nil {
			return fmt.Errorf("%s: reading jobs.#: %w", name, err)
		}
		for i := 0; i < count; i++ {
			prefix := fmt.Sprintf("jobs.%d.", i)
			if attrs[prefix+"job_id"] != *jobID {
				continue
			}
			if !want {
				return fmt.Errorf("%s lists job %s, want it filtered out", name, *jobID)
			}
			if attrs[prefix+"job_type"] != "expire" || attrs[prefix+"status"] != "completed" || attrs[prefix+"user"] == "" || attrs[prefix+"started"] == "" {
				return fmt.Errorf("%s lists job %s as type %q, status %q, user %q, started %q; want expire, completed, and a user and start time",
					name, *jobID, attrs[prefix+"job_type"], attrs[prefix+"status"], attrs[prefix+"user"], attrs[prefix+"started"])
			}
			return nil
		}
		if want {
			return fmt.Errorf("%s does not list job %s among %d job(s)", name, *jobID, count)
		}
		return nil
	}
}
