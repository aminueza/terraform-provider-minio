package minio

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
)

const serverConfigILMKey = "ilm"

// The defaults of ilm.DefaultKVS in MinIO (internal/config/ilm/ilm.go).
const (
	serverConfigILMDefaultTransitionWorkers = 100
	serverConfigILMDefaultExpirationWorkers = 100
)

func resourceMinioServerConfigILM() *schema.Resource {
	return &schema.Resource{
		Description:   "Manages the MinIO ILM subsystem, which sets the number of workers that transition objects to remote tiers and expire objects under lifecycle rules. MinIO applies the change without a restart. The resource owns the subsystem: an attribute left out of the configuration is set to the MinIO default, and destroying the resource resets the subsystem to its defaults. The `MINIO_ILM_TRANSITION_WORKERS` and `MINIO_ILM_EXPIRATION_WORKERS` environment variables, when set on the server, take precedence over this configuration.",
		CreateContext: minioServerConfigILMSet,
		ReadContext:   minioServerConfigILMRead,
		UpdateContext: minioServerConfigILMSet,
		DeleteContext: minioServerConfigILMDelete,
		Importer: &schema.ResourceImporter{
			StateContext: schema.ImportStatePassthroughContext,
		},
		Schema: map[string]*schema.Schema{
			"transition_workers": {
				Type:     schema.TypeInt,
				Optional: true,
				Default:  serverConfigILMDefaultTransitionWorkers,
				// A negative count passes MinIO's own checks and makes the
				// transition pool stop every worker it has.
				ValidateFunc: validation.IntAtLeast(1),
				Description:  "Number of workers that transition objects to remote tiers. Must be at least 1. Defaults to 100. The `transition_workers` key of the `api` subsystem (`minio_server_config_api`) sets the same worker pool, so manage it in one place only.",
			},
			"expiration_workers": {
				Type:         schema.TypeInt,
				Optional:     true,
				Default:      serverConfigILMDefaultExpirationWorkers,
				ValidateFunc: validation.IntAtLeast(1),
				Description:  "Number of workers that expire objects under lifecycle rules. Must be at least 1. Defaults to 100.",
			},
			"restart_required": {
				Type:        schema.TypeBool,
				Computed:    true,
				Description: "Whether a MinIO server restart is required.",
			},
		},
	}
}

func minioServerConfigILMSet(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	config := ServerConfigILMConfig(d, meta)

	cfgData := buildServerConfigILMCfgData(config)
	tflog.Debug(ctx, fmt.Sprintf("Setting ilm configuration: %s", cfgData))

	restart, err := config.MinioAdmin.SetConfigKV(ctx, serverConfigILMKey+" "+cfgData)
	if err != nil {
		return NewResourceError("setting ilm configuration", serverConfigILMKey, err)
	}

	d.SetId(serverConfigILMKey)
	if err := d.Set("restart_required", restart); err != nil {
		return NewResourceError("setting restart_required", serverConfigILMKey, err)
	}

	return minioServerConfigILMRead(ctx, d, meta)
}

func minioServerConfigILMRead(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	config := ServerConfigILMConfig(d, meta)

	tflog.Debug(ctx, "Reading ilm configuration")

	cfgMap, err := serverConfigSubsystemParams(ctx, config.MinioAdmin, serverConfigILMKey)
	if err != nil {
		return NewResourceError("reading ilm configuration", serverConfigILMKey, err)
	}

	d.SetId(serverConfigILMKey)

	for attr, def := range map[string]int{
		"transition_workers": serverConfigILMDefaultTransitionWorkers,
		"expiration_workers": serverConfigILMDefaultExpirationWorkers,
	} {
		workers := parseServerConfigILMWorkers(ctx, attr, cfgMap[attr], def)
		if err := d.Set(attr, workers); err != nil {
			return NewResourceError("setting "+attr, serverConfigILMKey, err)
		}
	}

	return nil
}

// parseServerConfigILMWorkers turns a stored worker count into the state
// value. An empty value runs with the default (ilm.LookupConfig uses
// GetWithDefault). MinIO stores a non-numeric value even though applying it
// fails, so such a value is read as 0: no configuration can hold 0, the next
// plan shows the difference and the apply writes a valid count back.
func parseServerConfigILMWorkers(ctx context.Context, attr, value string, def int) int {
	if value == "" {
		return def
	}
	n, err := strconv.Atoi(value)
	if err != nil {
		tflog.Warn(ctx, fmt.Sprintf("ilm %s stored on the server is not a number: %q", attr, value))
		return 0
	}
	return n
}

func minioServerConfigILMDelete(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	config := ServerConfigILMConfig(d, meta)

	tflog.Debug(ctx, "Resetting ilm configuration")

	if _, err := config.MinioAdmin.DelConfigKV(ctx, serverConfigILMKey); err != nil {
		if !strings.Contains(strings.ToLower(err.Error()), "not found") {
			return NewResourceError("resetting ilm configuration", serverConfigILMKey, err)
		}
	}

	d.SetId("")
	return nil
}

// buildServerConfigILMCfgData writes both keys every time: the resource owns
// the subsystem, so a count changed outside Terraform or an attribute
// removed from the configuration goes back to the configured or default
// value.
func buildServerConfigILMCfgData(config *S3MinioServerConfigILM) string {
	return fmt.Sprintf("transition_workers=%d expiration_workers=%d", config.TransitionWorkers, config.ExpirationWorkers)
}
