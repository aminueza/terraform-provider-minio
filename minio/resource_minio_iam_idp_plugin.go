package minio

import (
	"context"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
)

const idpPluginSubsystem = "identity_plugin"

func resourceMinioIAMIdpPlugin() *schema.Resource {
	return &schema.Resource{
		Description: "Manages the MinIO identity_plugin configuration: an external HTTP service that authenticates the tokens sent to the AssumeRoleWithCustomToken STS API. " +
			"MinIO sends a request to the plugin URL when the configuration is written and refuses it if the URL cannot be reached. " +
			"The plugin takes effect after a server restart. Destroying the resource resets the stored configuration, but the running server keeps the plugin until the next restart.",
		CreateContext: minioCreateIdpPlugin,
		ReadContext:   minioReadIdpPlugin,
		UpdateContext: minioUpdateIdpPlugin,
		DeleteContext: minioDeleteIdpPlugin,
		Importer: &schema.ResourceImporter{
			StateContext: schema.ImportStatePassthroughContext,
		},
		Schema: map[string]*schema.Schema{
			"url": {
				Type:         schema.TypeString,
				Required:     true,
				ValidateFunc: validation.All(validation.IsURLWithHTTPorHTTPS, validateConfigValue),
				Description:  "HTTP(S) endpoint of the identity plugin.",
			},
			"auth_token": {
				Type:         schema.TypeString,
				Optional:     true,
				Sensitive:    true,
				ValidateFunc: validateConfigValue,
				Description:  "Value MinIO sends as the Authorization header to the plugin, for example `Bearer <token>`. MinIO does not return this value on read; Terraform keeps the value from your configuration.",
			},
			"role_policy": {
				Type:         schema.TypeString,
				Required:     true,
				ValidateFunc: validation.All(validation.StringIsNotEmpty, validateConfigValue),
				Description:  "Comma-separated list of the policies applied to users the plugin authenticates.",
			},
			"role_id": {
				Type:     schema.TypeString,
				Optional: true,
				ValidateFunc: validation.StringMatch(regexp.MustCompile(`^[A-Za-z0-9_-]+$`),
					"role_id may only contain letters, digits, '_' and '-'"),
				Description: "Unique ID used to build the role ARN (arn:minio:iam:<region>::role/idmp-<role_id>). When empty, MinIO derives it from a hash of the URL.",
			},
			"comment": {
				Type:         schema.TypeString,
				Optional:     true,
				ValidateFunc: validateConfigValue,
				Description:  "Comment stored with the identity_plugin configuration.",
			},
			"restart_required": {
				Type:        schema.TypeBool,
				Computed:    true,
				Description: "Whether a MinIO server restart is required for the configuration to take effect.",
			},
		},
	}
}

func minioCreateIdpPlugin(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	config := IdpPluginConfig(d, meta)

	tflog.Debug(ctx, "Creating identity_plugin configuration", map[string]interface{}{"url": config.URL})

	restart, err := config.MinioAdmin.SetConfigKV(ctx, idpPluginSubsystem+" "+buildIdpPluginCfgData(config))
	if err != nil {
		return NewResourceError("creating identity_plugin configuration", idpPluginSubsystem, err)
	}

	d.SetId(idpPluginSubsystem)
	if diags := setResourceField(d, "restart_required", restart, idpPluginSubsystem); diags != nil {
		return diags
	}

	tflog.Debug(ctx, "Created identity_plugin configuration", map[string]interface{}{"restart_required": restart})

	return minioReadIdpPlugin(ctx, d, meta)
}

func minioReadIdpPlugin(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	config := IdpPluginConfig(d, meta)

	tflog.Debug(ctx, "Reading identity_plugin configuration")

	configData, err := config.MinioAdmin.GetConfigKV(ctx, idpPluginSubsystem)
	if err != nil {
		return NewResourceError("reading identity_plugin configuration", idpPluginSubsystem, err)
	}

	cfgMap, found := notifyTargetConfigParams(string(configData), idpPluginSubsystem)
	d.SetId(idpPluginSubsystem)

	if !found || len(cfgMap) == 0 {
		tflog.Warn(ctx, "identity_plugin response carried no keys, keeping state values")
		return nil
	}

	// identity_plugin is not a dynamic subsystem (config.SubSystemsDynamic):
	// get-config-kv serves the pre-restart config while a restart is pending.
	if d.Get("restart_required").(bool) {
		if !singletonRunningConfigMatchesState(parseConfigParams(buildIdpPluginCfgData(config)), cfgMap, "auth_token") {
			tflog.Warn(ctx, "identity_plugin still shows the pre-restart config, keeping configured values in state")
			return nil
		}
		if diags := setResourceField(d, "restart_required", false, idpPluginSubsystem); diags != nil {
			return diags
		}
	}

	// auth_token is a secret (HelpKV.Secret): the server leaves it out of the
	// response, so the state keeps the value from the configuration.
	for _, key := range []string{"url", "role_policy", "role_id", "comment"} {
		if diags := setResourceField(d, key, cfgMap[key], idpPluginSubsystem); diags != nil {
			return diags
		}
	}
	return nil
}

func minioUpdateIdpPlugin(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	config := IdpPluginConfig(d, meta)

	tflog.Debug(ctx, "Updating identity_plugin configuration", map[string]interface{}{"url": config.URL})

	restart, err := config.MinioAdmin.SetConfigKV(ctx, idpPluginSubsystem+" "+buildIdpPluginCfgData(config))
	if err != nil {
		return NewResourceError("updating identity_plugin configuration", idpPluginSubsystem, err)
	}

	if diags := setResourceField(d, "restart_required", restart, idpPluginSubsystem); diags != nil {
		return diags
	}

	tflog.Debug(ctx, "Updated identity_plugin configuration", map[string]interface{}{"restart_required": restart})

	return minioReadIdpPlugin(ctx, d, meta)
}

func minioDeleteIdpPlugin(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	config := IdpPluginConfig(d, meta)

	tflog.Debug(ctx, "Deleting identity_plugin configuration")

	if _, err := config.MinioAdmin.DelConfigKV(ctx, idpPluginSubsystem); err != nil && !isSingletonConfigMissing(err) {
		return NewResourceError("deleting identity_plugin configuration", idpPluginSubsystem, err)
	}

	d.SetId("")
	tflog.Debug(ctx, "Deleted identity_plugin configuration")

	return nil
}

// buildIdpPluginCfgData sends every key of the singleton, the empty ones as
// key=: set-config-kv merges into the stored config, so a key left out would
// keep a value removed from the configuration or set outside Terraform.
func buildIdpPluginCfgData(config *S3MinioIdpPlugin) string {
	return strings.Join([]string{
		buildConfigParam("url", config.URL),
		buildConfigParam("auth_token", config.AuthToken),
		buildConfigParam("role_policy", config.RolePolicy),
		buildConfigParam("role_id", config.RoleID),
		buildConfigParam("comment", config.Comment),
	}, " ")
}
