package minio

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/acctest"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/tags"
)

func TestAccMinioBucketMetadataImportAction_importsExportedMetadata(t *testing.T) {
	if os.Getenv("TF_ACC") == "" {
		t.Skip("acceptance test requires TF_ACC")
	}
	testAccPreCheck(t)
	testAccRequireTerraform(t, 1, 14)
	ctx := context.Background()
	client := testAccClient()
	bucket := "tfacc-meta-action-" + acctest.RandString(8)
	if err := client.S3Client.MakeBucket(ctx, bucket, minio.MakeBucketOptions{}); err != nil {
		t.Fatalf("creating the metadata test bucket: %v", err)
	}
	t.Cleanup(func() {
		if err := client.S3Client.RemoveBucket(context.Background(), bucket); err != nil {
			t.Errorf("removing the metadata test bucket: %v", err)
		}
	})

	originalTags, err := tags.MapToBucketTags(map[string]string{
		"Environment": "production",
		"Application": "metadata-action",
	})
	if err != nil {
		t.Fatalf("building the original tags: %v", err)
	}
	if err := client.S3Client.SetBucketTagging(ctx, bucket, originalTags); err != nil {
		t.Fatalf("setting the original tags: %v", err)
	}
	reader, err := client.S3Admin.ExportBucketMetadata(ctx, bucket)
	if err != nil {
		t.Fatalf("exporting bucket metadata: %v", err)
	}
	exported, err := io.ReadAll(reader)
	if err != nil {
		_ = reader.Close()
		t.Fatalf("reading the bucket metadata export: %v", err)
	}
	if err := reader.Close(); err != nil {
		t.Fatalf("closing the bucket metadata export: %v", err)
	}

	changedTags, err := tags.MapToBucketTags(map[string]string{
		"Environment": "staging",
		"Application": "changed",
	})
	if err != nil {
		t.Fatalf("building the changed tags: %v", err)
	}
	if err := client.S3Client.SetBucketTagging(ctx, bucket, changedTags); err != nil {
		t.Fatalf("changing the tags after export: %v", err)
	}

	resource.Test(t, resource.TestCase{
		PreCheck: func() {
			testAccPreCheck(t)
			testAccRequireTerraform(t, 1, 14)
		},
		ProtoV6ProviderFactories: testAccMuxProviderFactories(),
		Steps: []resource.TestStep{
			{
				Config: fmt.Sprintf(`
action "minio_bucket_metadata_import" "import" {
  config {
    bucket   = %q
    metadata = %q
    timeout  = "5m"
  }
}

resource "terraform_data" "import" {
  input = %q

  lifecycle {
    action_trigger {
      events  = [after_create]
      actions = [action.minio_bucket_metadata_import.import]
    }
  }
}
`, bucket, base64.StdEncoding.EncodeToString(exported), bucket),
				Check: func(*terraform.State) error {
					got, err := client.S3Client.GetBucketTagging(context.Background(), bucket)
					if err != nil {
						return fmt.Errorf("reading bucket tags after import: %w", err)
					}
					gotTags := got.ToMap()
					if len(gotTags) != 2 || gotTags["Environment"] != "production" || gotTags["Application"] != "metadata-action" {
						return fmt.Errorf("bucket tags after import = %v, want the exported Environment=production and Application=metadata-action", gotTags)
					}
					return nil
				},
			},
		},
	})
}
