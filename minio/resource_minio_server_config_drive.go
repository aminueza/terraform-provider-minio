package minio

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

const serverConfigDriveKey = "drive"

// serverConfigDriveDefaultMaxTimeout is the default of drive.DefaultKVS in
// MinIO (internal/config/drive/drive.go).
const serverConfigDriveDefaultMaxTimeout = "30s"

func resourceMinioServerConfigDrive() *schema.Resource {
	return &schema.Resource{
		Description:   "Manages the MinIO drive subsystem, which sets the per-call timeout of drive operations. MinIO applies the change without a restart. The resource owns the subsystem: leaving `max_timeout` out of the configuration sets the MinIO default, and destroying the resource resets the subsystem to its defaults. The `MINIO_DRIVE_MAX_TIMEOUT` environment variable, when set on the server, takes precedence over this configuration.",
		CreateContext: minioServerConfigDriveSet,
		ReadContext:   minioServerConfigDriveRead,
		UpdateContext: minioServerConfigDriveSet,
		DeleteContext: minioServerConfigDriveDelete,
		Importer: &schema.ResourceImporter{
			StateContext: schema.ImportStatePassthroughContext,
		},
		Schema: map[string]*schema.Schema{
			"max_timeout": {
				Type:             schema.TypeString,
				Optional:         true,
				Default:          serverConfigDriveDefaultMaxTimeout,
				ValidateDiagFunc: validateServerConfigDriveMaxTimeout,
				DiffSuppressFunc: suppressEquivalentDurationDiff,
				Description:      "Maximum time a single drive operation may take before MinIO treats the drive as unresponsive. A Go duration longer than one second, such as \"45s\" or \"2m\". Defaults to \"30s\".",
			},
			"restart_required": {
				Type:        schema.TypeBool,
				Computed:    true,
				Description: "Whether a MinIO server restart is required.",
			},
		},
	}
}

func minioServerConfigDriveSet(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	config := ServerConfigDriveConfig(d, meta)

	cfgData := buildServerConfigDriveCfgData(config)
	tflog.Debug(ctx, fmt.Sprintf("Setting drive configuration: %s", cfgData))

	restart, err := config.MinioAdmin.SetConfigKV(ctx, serverConfigDriveKey+" "+cfgData)
	if err != nil {
		return NewResourceError("setting drive configuration", serverConfigDriveKey, err)
	}

	d.SetId(serverConfigDriveKey)
	if err := d.Set("restart_required", restart); err != nil {
		return NewResourceError("setting restart_required", serverConfigDriveKey, err)
	}

	return minioServerConfigDriveRead(ctx, d, meta)
}

func minioServerConfigDriveRead(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	config := ServerConfigDriveConfig(d, meta)

	tflog.Debug(ctx, "Reading drive configuration")

	cfgMap, err := serverConfigSubsystemParams(ctx, config.MinioAdmin, serverConfigDriveKey)
	if err != nil {
		return NewResourceError("reading drive configuration", serverConfigDriveKey, err)
	}

	d.SetId(serverConfigDriveKey)

	// An empty value runs with the default (drive.LookupConfig uses
	// GetWithDefault).
	maxTimeout := cfgMap["max_timeout"]
	if maxTimeout == "" {
		maxTimeout = serverConfigDriveDefaultMaxTimeout
	}
	if err := d.Set("max_timeout", maxTimeout); err != nil {
		return NewResourceError("setting max_timeout", serverConfigDriveKey, err)
	}

	return nil
}

func minioServerConfigDriveDelete(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	config := ServerConfigDriveConfig(d, meta)

	tflog.Debug(ctx, "Resetting drive configuration")

	if _, err := config.MinioAdmin.DelConfigKV(ctx, serverConfigDriveKey); err != nil {
		if !strings.Contains(strings.ToLower(err.Error()), "not found") {
			return NewResourceError("resetting drive configuration", serverConfigDriveKey, err)
		}
	}

	d.SetId("")
	return nil
}

func buildServerConfigDriveCfgData(config *S3MinioServerConfigDrive) string {
	return "max_timeout=" + config.MaxTimeout
}

// validateServerConfigDriveMaxTimeout rejects what MinIO stores without an
// error and then ignores: drive.LookupConfig and getMaxTimeout fall back to
// 30s for a value that does not parse and for any duration of one second or
// less, so such a value would apply cleanly and never take effect.
func validateServerConfigDriveMaxTimeout(v interface{}, _ cty.Path) diag.Diagnostics {
	value := v.(string)
	d, err := time.ParseDuration(value)
	if err != nil {
		return diag.Errorf("max_timeout must be a valid duration such as \"45s\" or \"2m\", got: %q", value)
	}
	if d <= time.Second {
		return diag.Errorf("max_timeout must be longer than 1s, got: %q; MinIO ignores a shorter timeout and uses 30s", value)
	}
	return nil
}
