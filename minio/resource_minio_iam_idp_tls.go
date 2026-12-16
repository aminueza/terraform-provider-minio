package minio

import (
	"context"
	"strings"

	"github.com/hashicorp/terraform-plugin-log/tflog"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

const idpTLSSubsystem = "identity_tls"

func resourceMinioIAMIdpTLS() *schema.Resource {
	return &schema.Resource{
		Description: "Manages the MinIO identity_tls configuration of the X.509 client certificate STS API (AssumeRoleWithCertificate). " +
			"The STS API itself is turned on with the MINIO_IDENTITY_TLS_ENABLE environment variable on a server that serves TLS; this resource only sets whether client certificates are verified. " +
			"The setting takes effect after a server restart. Destroying the resource resets the stored configuration to the defaults, but the running server keeps the old value until the next restart.",
		CreateContext: minioCreateIdpTLS,
		ReadContext:   minioReadIdpTLS,
		UpdateContext: minioUpdateIdpTLS,
		DeleteContext: minioDeleteIdpTLS,
		Importer: &schema.ResourceImporter{
			StateContext: schema.ImportStatePassthroughContext,
		},
		Schema: map[string]*schema.Schema{
			"skip_verify": {
				Type:        schema.TypeBool,
				Optional:    true,
				Default:     false,
				Description: "Trust client certificates without verifying them. Any client can then obtain temporary credentials for any policy, including admin policies, so only use this for debugging or testing.",
			},
			"comment": {
				Type:         schema.TypeString,
				Optional:     true,
				ValidateFunc: validateConfigValue,
				Description:  "Comment stored with the identity_tls configuration.",
			},
			"restart_required": {
				Type:        schema.TypeBool,
				Computed:    true,
				Description: "Whether a MinIO server restart is required for the configuration to take effect.",
			},
		},
	}
}

func minioCreateIdpTLS(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	config := IdpTLSConfig(d, meta)

	tflog.Debug(ctx, "Creating identity_tls configuration")

	restart, err := config.MinioAdmin.SetConfigKV(ctx, idpTLSSubsystem+" "+buildIdpTLSCfgData(config))
	if err != nil {
		return NewResourceError("creating identity_tls configuration", idpTLSSubsystem, err)
	}

	d.SetId(idpTLSSubsystem)
	if diags := setResourceField(d, "restart_required", restart, idpTLSSubsystem); diags != nil {
		return diags
	}

	tflog.Debug(ctx, "Created identity_tls configuration", map[string]interface{}{"restart_required": restart})

	return minioReadIdpTLS(ctx, d, meta)
}

func minioReadIdpTLS(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	config := IdpTLSConfig(d, meta)

	tflog.Debug(ctx, "Reading identity_tls configuration")

	configData, err := config.MinioAdmin.GetConfigKV(ctx, idpTLSSubsystem)
	if err != nil {
		return NewResourceError("reading identity_tls configuration", idpTLSSubsystem, err)
	}

	cfgMap, found := notifyTargetConfigParams(string(configData), idpTLSSubsystem)
	d.SetId(idpTLSSubsystem)

	if !found || len(cfgMap) == 0 {
		tflog.Warn(ctx, "identity_tls response carried no keys, keeping state values")
		return nil
	}

	// identity_tls is not a dynamic subsystem (config.SubSystemsDynamic):
	// get-config-kv serves the pre-restart config while a restart is pending,
	// so loading it would put the old values back into state.
	if d.Get("restart_required").(bool) {
		if !singletonRunningConfigMatchesState(parseConfigParams(buildIdpTLSCfgData(config)), cfgMap) {
			tflog.Warn(ctx, "identity_tls still shows the pre-restart config, keeping configured values in state")
			return nil
		}
		if diags := setResourceField(d, "restart_required", false, idpTLSSubsystem); diags != nil {
			return diags
		}
	}

	return readIdpTLSFields(cfgMap, d)
}

func readIdpTLSFields(cfgMap map[string]string, d *schema.ResourceData) diag.Diagnostics {
	skipVerify := false
	if v := cfgMap["skip_verify"]; v != "" {
		parsed, err := parseMinioBool(v)
		if err != nil {
			return NewResourceError("parsing skip_verify", idpTLSSubsystem, err)
		}
		skipVerify = parsed
	}
	if diags := setResourceField(d, "skip_verify", skipVerify, idpTLSSubsystem); diags != nil {
		return diags
	}
	return setResourceField(d, "comment", cfgMap["comment"], idpTLSSubsystem)
}

func minioUpdateIdpTLS(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	config := IdpTLSConfig(d, meta)

	tflog.Debug(ctx, "Updating identity_tls configuration")

	restart, err := config.MinioAdmin.SetConfigKV(ctx, idpTLSSubsystem+" "+buildIdpTLSCfgData(config))
	if err != nil {
		return NewResourceError("updating identity_tls configuration", idpTLSSubsystem, err)
	}

	if diags := setResourceField(d, "restart_required", restart, idpTLSSubsystem); diags != nil {
		return diags
	}

	tflog.Debug(ctx, "Updated identity_tls configuration", map[string]interface{}{"restart_required": restart})

	return minioReadIdpTLS(ctx, d, meta)
}

func minioDeleteIdpTLS(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	config := IdpTLSConfig(d, meta)

	tflog.Debug(ctx, "Deleting identity_tls configuration")

	if _, err := config.MinioAdmin.DelConfigKV(ctx, idpTLSSubsystem); err != nil && !isSingletonConfigMissing(err) {
		return NewResourceError("deleting identity_tls configuration", idpTLSSubsystem, err)
	}

	d.SetId("")
	tflog.Debug(ctx, "Deleted identity_tls configuration")

	return nil
}

// buildIdpTLSCfgData sends every key of the subsystem: set-config-kv merges
// into the stored config, so a comment the configuration removed is sent
// empty, or the server keeps the old one.
func buildIdpTLSCfgData(config *S3MinioIdpTLS) string {
	skipVerify := "skip_verify=off"
	if config.SkipVerify {
		skipVerify = "skip_verify=on"
	}
	return strings.Join([]string{skipVerify, buildConfigParam("comment", config.Comment)}, " ")
}

// singletonRunningConfigMatchesState reports whether the config a singleton
// subsystem reports agrees with what the provider writes for the current
// state. The resource sends every key, so a key the server reports with
// another value, or a non-empty key the server does not report, means the
// response is the pre-restart config. A key missing from the response counts
// as empty, because the server leaves out a comment that was never set. A
// secret key the server redacts (HelpKV.Secret) is left out of the response
// whenever it is set, so it is never compared while set, and an emptied one
// must be printed as key=: its absence means the server still holds a value.
func singletonRunningConfigMatchesState(intended, cfgMap map[string]string, secretKeys ...string) bool {
	secret := make(map[string]bool, len(secretKeys))
	for _, key := range secretKeys {
		secret[key] = true
	}
	keys := make(map[string]bool, len(intended)+len(cfgMap))
	for key := range intended {
		keys[key] = true
	}
	for key := range cfgMap {
		keys[key] = true
	}
	for key := range keys {
		if secret[key] {
			if intended[key] != "" {
				continue
			}
			if v, printed := cfgMap[key]; !printed || v != "" {
				return false
			}
			continue
		}
		if cfgMap[key] != intended[key] {
			return false
		}
	}
	return true
}

// isSingletonConfigMissing reports whether a del-config-kv error only says
// there is nothing to delete.
func isSingletonConfigMissing(err error) bool {
	msg := strings.ToLower(err.Error())
	return isIDPConfigNotFound(err) || strings.Contains(msg, "there is no target")
}
