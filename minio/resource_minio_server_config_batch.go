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

const serverConfigBatchKey = "batch"

// serverConfigBatchDefaultWait is the default of every key in
// batch.DefaultKVS in MinIO (internal/config/batch/batch.go): no wait
// between objects.
const serverConfigBatchDefaultWait = "0ms"

var serverConfigBatchKeys = []string{
	"replication_workers_wait",
	"keyrotation_workers_wait",
	"expiration_workers_wait",
}

func resourceMinioServerConfigBatch() *schema.Resource {
	waitSchema := func(key, job string) *schema.Schema {
		return &schema.Schema{
			Type:             schema.TypeString,
			Optional:         true,
			Default:          serverConfigBatchDefaultWait,
			ValidateDiagFunc: validateServerConfigBatchWait(key),
			DiffSuppressFunc: suppressEquivalentDurationDiff,
			Description:      fmt.Sprintf("Maximum time a batch %s job sleeps between objects, to slow the job down. A Go duration such as \"500ms\" or \"1s\"; must not be negative. Defaults to \"0ms\" (no wait).", job),
		}
	}

	return &schema.Resource{
		Description:   "Manages the MinIO batch subsystem, which sets how long batch replication, key rotation and expiration jobs wait between objects. MinIO applies the change without a restart. The resource owns the subsystem: an attribute left out of the configuration is set to the MinIO default, and destroying the resource resets the subsystem to its defaults. The `MINIO_BATCH_*_WORKERS_WAIT` environment variables, when set on the server, take precedence over this configuration.",
		CreateContext: minioServerConfigBatchSet,
		ReadContext:   minioServerConfigBatchRead,
		UpdateContext: minioServerConfigBatchSet,
		DeleteContext: minioServerConfigBatchDelete,
		Importer: &schema.ResourceImporter{
			StateContext: schema.ImportStatePassthroughContext,
		},
		Schema: map[string]*schema.Schema{
			"replication_workers_wait": waitSchema("replication_workers_wait", "replication"),
			"keyrotation_workers_wait": waitSchema("keyrotation_workers_wait", "key rotation"),
			"expiration_workers_wait":  waitSchema("expiration_workers_wait", "expiration"),
			"restart_required": {
				Type:        schema.TypeBool,
				Computed:    true,
				Description: "Whether a MinIO server restart is required.",
			},
		},
	}
}

func minioServerConfigBatchSet(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	config := ServerConfigBatchConfig(d, meta)

	cfgData := buildServerConfigBatchCfgData(config)
	tflog.Debug(ctx, fmt.Sprintf("Setting batch configuration: %s", cfgData))

	restart, err := config.MinioAdmin.SetConfigKV(ctx, serverConfigBatchKey+" "+cfgData)
	if err != nil {
		return NewResourceError("setting batch configuration", serverConfigBatchKey, err)
	}

	d.SetId(serverConfigBatchKey)
	if err := d.Set("restart_required", restart); err != nil {
		return NewResourceError("setting restart_required", serverConfigBatchKey, err)
	}

	return minioServerConfigBatchRead(ctx, d, meta)
}

func minioServerConfigBatchRead(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	config := ServerConfigBatchConfig(d, meta)

	tflog.Debug(ctx, "Reading batch configuration")

	cfgMap, err := serverConfigSubsystemParams(ctx, config.MinioAdmin, serverConfigBatchKey)
	if err != nil {
		return NewResourceError("reading batch configuration", serverConfigBatchKey, err)
	}

	d.SetId(serverConfigBatchKey)

	for _, key := range serverConfigBatchKeys {
		// An empty value runs with the default (batch.LookupConfig uses
		// GetWithDefault).
		value := cfgMap[key]
		if value == "" {
			value = serverConfigBatchDefaultWait
		}
		if err := d.Set(key, value); err != nil {
			return NewResourceError("setting "+key, serverConfigBatchKey, err)
		}
	}

	return nil
}

func minioServerConfigBatchDelete(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	config := ServerConfigBatchConfig(d, meta)

	tflog.Debug(ctx, "Resetting batch configuration")

	if _, err := config.MinioAdmin.DelConfigKV(ctx, serverConfigBatchKey); err != nil {
		if !strings.Contains(strings.ToLower(err.Error()), "not found") {
			return NewResourceError("resetting batch configuration", serverConfigBatchKey, err)
		}
	}

	d.SetId("")
	return nil
}

// buildServerConfigBatchCfgData writes every key each time: the resource
// owns the subsystem, so a wait changed outside Terraform or an attribute
// removed from the configuration goes back to the configured or default
// value.
func buildServerConfigBatchCfgData(config *S3MinioServerConfigBatch) string {
	return fmt.Sprintf("replication_workers_wait=%s keyrotation_workers_wait=%s expiration_workers_wait=%s",
		config.ReplicationWorkersWait, config.KeyRotationWorkersWait, config.ExpirationWorkersWait)
}

// validateServerConfigBatchWait accepts what batch.LookupConfig accepts: a
// Go duration that is not negative.
func validateServerConfigBatchWait(key string) schema.SchemaValidateDiagFunc {
	return func(v interface{}, _ cty.Path) diag.Diagnostics {
		value := v.(string)
		d, err := time.ParseDuration(value)
		if err != nil {
			return diag.Errorf("%s must be a valid duration such as \"500ms\" or \"1s\", got: %q", key, value)
		}
		if d < 0 {
			return diag.Errorf("%s must not be a negative duration, got: %q", key, value)
		}
		return nil
	}
}

// suppressEquivalentDurationDiff hides a difference between two spellings
// of the same duration, such as "0ms" and "0s" or "60s" and "1m". MinIO
// stores a duration as the text it was given, so a value written outside
// Terraform in another spelling is not drift.
func suppressEquivalentDurationDiff(_, oldValue, newValue string, _ *schema.ResourceData) bool {
	oldDuration, err := time.ParseDuration(oldValue)
	if err != nil {
		return false
	}
	newDuration, err := time.ParseDuration(newValue)
	if err != nil {
		return false
	}
	return oldDuration == newDuration
}
