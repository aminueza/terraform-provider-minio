package minio

import (
	"context"
	"fmt"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

func resourceMinioConfigRestore() *schema.Resource {
	return &schema.Resource{
		CreateContext: minioCreateConfigRestore,
		ReadContext:   minioReadConfigRestore,
		DeleteContext: minioDeleteConfigRestore,
		Importer: &schema.ResourceImporter{
			StateContext: schema.ImportStatePassthroughContext,
		},
		Description: "Restores MinIO configuration from a previous point in history. " +
			"Use with minio_config_history data source to identify restore points.",

		Schema: map[string]*schema.Schema{
			"restore_id": {
				Type:        schema.TypeString,
				Required:    true,
				ForceNew:    true,
				Description: "The config history restore ID to restore.",
			},
			"data": {
				Type:      schema.TypeString,
				Computed:  true,
				Sensitive: true,
				Description: "The configuration data of the restored history entry, read when the restore runs. " +
					"MinIO deletes the entry after the restore, so an import leaves this empty.",
			},
		},
	}
}

func minioCreateConfigRestore(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	client := meta.(*S3MinioClient)
	restoreID := d.Get("restore_id").(string)

	// RestoreConfigHistoryKVHandler deletes the entry after the restore, so
	// its data can only be read before the call.
	history, err := listConfigHistory(ctx, client, configHistoryLimit)
	if err != nil {
		return NewResourceError("listing config history", restoreID, err)
	}
	data, found := "", false
	for _, entry := range history {
		if entry.RestoreID == restoreID {
			data, found = entry.Data, true
			break
		}
	}
	if !found {
		return NewResourceError("restoring config", restoreID, fmt.Errorf("no config history entry has this restore ID"))
	}

	tflog.Debug(ctx, fmt.Sprintf("Restoring config from history ID: %s", restoreID))

	if err := client.S3Admin.RestoreConfigHistoryKV(ctx, restoreID); err != nil {
		return NewResourceError("restoring config", restoreID, err)
	}

	d.SetId(restoreID)
	if err := d.Set("data", data); err != nil {
		return NewResourceError("setting data", restoreID, err)
	}

	tflog.Debug(ctx, fmt.Sprintf("Restored config from: %s", restoreID))
	return minioReadConfigRestore(ctx, d, meta)
}

func minioReadConfigRestore(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	restoreID := d.Id()

	tflog.Debug(ctx, fmt.Sprintf("Reading config restore: %s", restoreID))

	if restoreID == "" {
		return nil
	}

	if err := d.Set("restore_id", restoreID); err != nil {
		return NewResourceError("setting restore_id", restoreID, err)
	}

	return nil
}

func minioDeleteConfigRestore(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	tflog.Debug(ctx, fmt.Sprintf("Deleting config restore resource: %s", d.Id()))
	d.SetId("")
	return nil
}
