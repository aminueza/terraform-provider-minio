package minio

import (
	"context"
	"fmt"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"strings"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
	"github.com/minio/madmin-go/v4"
)

func resourceMinioIAMIdpOpenId() *schema.Resource {
	return &schema.Resource{
		Description:   "Manages an OpenID Connect (OIDC) identity provider configuration for MinIO SSO.",
		CreateContext: minioCreateIdpOpenId,
		ReadContext:   minioReadIdpOpenId,
		UpdateContext: minioUpdateIdpOpenId,
		DeleteContext: minioDeleteIdpOpenId,
		Importer: &schema.ResourceImporter{
			StateContext: schema.ImportStatePassthroughContext,
		},
		CustomizeDiff: func(ctx context.Context, d *schema.ResourceDiff, meta interface{}) error {
			legacySecret := strings.TrimSpace(d.Get("client_secret").(string))
			secretWO, hasSecretWO, err := getRawConfigStringAttr(d.GetRawConfig(), "client_secret_wo", "client_secret_wo")
			if err != nil {
				return err
			}

			if legacySecret != "" && hasSecretWO {
				return fmt.Errorf("client_secret and client_secret_wo cannot be set together")
			}

			if d.Id() == "" && legacySecret == "" && secretWO == "" {
				return fmt.Errorf("one of client_secret or client_secret_wo must be provided")
			}

			return nil
		},
		Schema: map[string]*schema.Schema{
			"name": {
				Type:        schema.TypeString,
				Optional:    true,
				Default:     "_",
				ForceNew:    true,
				Description: "Name for this OIDC configuration. Use '_' (default) for the primary configuration or any identifier for named configurations.",
			},
			"config_url": {
				Type:         schema.TypeString,
				Required:     true,
				ValidateFunc: validateConfigValue,
				Description:  "URL to the OpenID Connect discovery document (e.g., https://accounts.example.com/.well-known/openid-configuration).",
			},
			"client_id": {
				Type:         schema.TypeString,
				Required:     true,
				ValidateFunc: validateConfigValue,
				Description:  "OAuth2 client ID registered with the identity provider.",
			},
			"client_secret": {
				Type:      schema.TypeString,
				Optional:  true,
				Sensitive: true,
				ConflictsWith: []string{
					"client_secret_wo",
					"client_secret_wo_version",
				},
				ValidateFunc: validateConfigValue,
				Description:  "OAuth2 client secret registered with the identity provider. MinIO does not return this value on read; Terraform keeps the value from your configuration.",
			},
			"client_secret_wo": {
				Type:      schema.TypeString,
				Optional:  true,
				WriteOnly: true,
				Sensitive: true,
				RequiredWith: []string{
					"client_secret_wo_version",
				},
				ConflictsWith: []string{
					"client_secret",
				},
				ValidateFunc: validateConfigValue,
				Description:  "Write-only OAuth2 client secret for this OIDC configuration.",
			},
			"client_secret_wo_version": {
				Type:     schema.TypeInt,
				Optional: true,
				RequiredWith: []string{
					"client_secret_wo",
				},
				ConflictsWith: []string{
					"client_secret",
				},
				ValidateFunc: validation.IntAtLeast(1),
				Description:  "Version identifier for client_secret_wo. Change this value to trigger updates when using client_secret_wo.",
			},
			"claim_name": {
				Type:         schema.TypeString,
				Optional:     true,
				ValidateFunc: validateConfigValue,
				Description:  "JWT claim attribute used to identify the policy for the authenticated user. Defaults to 'policy'. Cannot be set together with role_policy.",
			},
			"claim_prefix": {
				Type:          schema.TypeString,
				Optional:      true,
				Default:       "",
				ConflictsWith: []string{"role_policy"},
				ValidateFunc:  validateConfigValue,
				Description:   "Prefix to apply to JWT claim values when looking up policies. Cannot be set together with role_policy.",
			},
			"scopes": {
				Type:         schema.TypeString,
				Optional:     true,
				Default:      "",
				ValidateFunc: validateConfigValue,
				Description:  "Comma-separated list of OAuth2 scopes to request (e.g., 'openid,email,profile').",
			},
			"redirect_uri": {
				Type:         schema.TypeString,
				Optional:     true,
				Default:      "",
				ValidateFunc: validateConfigValue,
				Description:  "Redirect URI registered with the identity provider for the OAuth2 callback.",
			},
			"display_name": {
				Type:         schema.TypeString,
				Optional:     true,
				Default:      "",
				ValidateFunc: validateConfigValue,
				Description:  "Display name for this identity provider shown on the MinIO login screen.",
			},
			"comment": {
				Type:         schema.TypeString,
				Optional:     true,
				Default:      "",
				ValidateFunc: validateConfigValue,
				Description:  "Comment or description for this OIDC configuration.",
			},
			"role_policy": {
				Type:          schema.TypeString,
				Optional:      true,
				Default:       "",
				ConflictsWith: []string{"claim_name", "claim_prefix"},
				ValidateFunc:  validateConfigValue,
				Description:   "Policy for role-based OIDC access. When set, MinIO uses a role ARN approach and ignores claim_name/claim_prefix. Cannot be set together with claim_name or claim_prefix.",
			},
			"enable": {
				Type:        schema.TypeBool,
				Optional:    true,
				Default:     true,
				Description: "Whether this OIDC configuration is enabled.",
			},
			"restart_required": {
				Type:        schema.TypeBool,
				Computed:    true,
				Description: "Indicates whether a MinIO server restart is required for the configuration to take effect.",
			},
		},
	}
}

func minioCreateIdpOpenId(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	config := IdpOpenIdConfig(d, meta)
	clientSecretWO, hasClientSecretWO, err := getWriteOnlyStringAt(d, cty.GetAttrPath("client_secret_wo"), "client_secret_wo")
	if err != nil {
		return NewResourceError("retrieving client_secret_wo", config.Name, err)
	}
	if hasClientSecretWO {
		config.ClientSecret = clientSecretWO
	}
	if strings.TrimSpace(config.ClientSecret) == "" {
		return NewResourceError("creating OIDC IDP configuration", config.Name, fmt.Errorf("one of client_secret or client_secret_wo must be provided"))
	}

	tflog.Debug(ctx, fmt.Sprintf("Creating OIDC IDP configuration: %s", config.Name))

	cfgData := buildIdpOpenIdCfgData(config)
	restart, err := config.MinioAdmin.AddOrUpdateIDPConfig(ctx, madmin.OpenidIDPCfg, config.Name, cfgData, false)
	if err != nil {
		return NewResourceError("creating OIDC IDP configuration", config.Name, err)
	}

	d.SetId(config.Name)
	if setErr := d.Set("restart_required", restart); setErr != nil {
		return NewResourceError("setting restart_required", config.Name, setErr)
	}

	tflog.Debug(ctx, fmt.Sprintf("Created OIDC IDP configuration: %s (restart_required=%v)", config.Name, restart))

	return minioReadIdpOpenIdAfterWrite(ctx, d, meta)
}

func minioReadIdpOpenId(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	return minioReadIdpOpenIdConfig(ctx, d, meta, false)
}

func minioReadIdpOpenIdAfterWrite(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	return minioReadIdpOpenIdConfig(ctx, d, meta, true)
}

func minioReadIdpOpenIdConfig(ctx context.Context, d *schema.ResourceData, meta interface{}, afterWrite bool) diag.Diagnostics {
	minioAdmin := meta.(*S3MinioClient).S3Admin
	cfgName := d.Id()

	tflog.Debug(ctx, fmt.Sprintf("Reading OIDC IDP configuration: %s", cfgName))

	cfg, err := minioAdmin.GetIDPConfig(ctx, madmin.OpenidIDPCfg, cfgName)
	if err != nil {
		if isIDPConfigNotFound(err) {
			// MinIO's identity_openid subsystem does not surface a newly written
			// named configuration through GetIDPConfig until the server restarts.
			// Treat not-found as "pending restart" both right after a write and on
			// any later refresh while a restart is still outstanding, so a plan
			// that runs before the operator restarts MinIO does not spuriously drop
			// the resource from state (which previously surfaced as issue #1014).
			if afterWrite || d.Get("restart_required").(bool) {
				tflog.Warn(ctx, fmt.Sprintf("OIDC IDP configuration %s is not yet visible; a MinIO server restart is required for it to take effect. Keeping configured values in state", cfgName))
				return nil
			}
			tflog.Warn(ctx, fmt.Sprintf("OIDC IDP configuration %s no longer exists, removing from state", cfgName))
			d.SetId("")
			return nil
		}
		return NewResourceError("reading OIDC IDP configuration", cfgName, err)
	}

	cfgMap := idpCfgInfoToMap(cfg.Info)

	if setErr := d.Set("name", cfgName); setErr != nil {
		return NewResourceError("setting name", cfgName, setErr)
	}

	if v, ok := cfgMap["config_url"]; ok {
		if setErr := d.Set("config_url", v); setErr != nil {
			return NewResourceError("setting config_url", cfgName, setErr)
		}
	}

	if v, ok := cfgMap["client_id"]; ok {
		if setErr := d.Set("client_id", v); setErr != nil {
			return NewResourceError("setting client_id", cfgName, setErr)
		}
	}

	if v, ok := cfgMap["claim_name"]; ok {
		if setErr := d.Set("claim_name", v); setErr != nil {
			return NewResourceError("setting claim_name", cfgName, setErr)
		}
	}

	if v, ok := cfgMap["claim_prefix"]; ok {
		if setErr := d.Set("claim_prefix", v); setErr != nil {
			return NewResourceError("setting claim_prefix", cfgName, setErr)
		}
	}

	if v, ok := cfgMap["scopes"]; ok {
		if setErr := d.Set("scopes", v); setErr != nil {
			return NewResourceError("setting scopes", cfgName, setErr)
		}
	}

	if v, ok := cfgMap["redirect_uri"]; ok {
		if setErr := d.Set("redirect_uri", v); setErr != nil {
			return NewResourceError("setting redirect_uri", cfgName, setErr)
		}
	}

	if v, ok := cfgMap["display_name"]; ok {
		if setErr := d.Set("display_name", v); setErr != nil {
			return NewResourceError("setting display_name", cfgName, setErr)
		}
	}

	if v, ok := cfgMap["comment"]; ok {
		if setErr := d.Set("comment", v); setErr != nil {
			return NewResourceError("setting comment", cfgName, setErr)
		}
	}

	if v, ok := cfgMap["role_policy"]; ok {
		if setErr := d.Set("role_policy", v); setErr != nil {
			return NewResourceError("setting role_policy", cfgName, setErr)
		}
	}

	if v, ok := cfgMap["enable"]; ok {
		enable, parseErr := parseMinioBool(v)
		if parseErr != nil {
			return NewResourceError("parsing enable", cfgName, parseErr)
		}
		if setErr := d.Set("enable", enable); setErr != nil {
			return NewResourceError("setting enable", cfgName, setErr)
		}
	}

	return nil
}

func minioUpdateIdpOpenId(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	config := IdpOpenIdConfig(d, meta)
	clientSecretWO, hasClientSecretWO, err := getWriteOnlyStringAt(d, cty.GetAttrPath("client_secret_wo"), "client_secret_wo")
	if err != nil {
		return NewResourceError("retrieving client_secret_wo", config.Name, err)
	}
	if hasClientSecretWO {
		config.ClientSecret = clientSecretWO
	}
	_, hasClientSecretWOVersion := d.GetOk("client_secret_wo_version")
	hasClientSecretWOChange := d.HasChange("client_secret_wo_version") && hasClientSecretWOVersion
	if hasClientSecretWOChange && !hasClientSecretWO {
		return NewResourceError("updating OIDC IDP configuration", config.Name, fmt.Errorf("client_secret_wo must be provided when client_secret_wo_version changes"))
	}

	tflog.Debug(ctx, fmt.Sprintf("Updating OIDC IDP configuration: %s", config.Name))

	cfgData := buildIdpOpenIdCfgData(config)
	restart, err := config.MinioAdmin.AddOrUpdateIDPConfig(ctx, madmin.OpenidIDPCfg, config.Name, cfgData, true)
	if err != nil {
		return NewResourceError("updating OIDC IDP configuration", config.Name, err)
	}

	if setErr := d.Set("restart_required", restart); setErr != nil {
		return NewResourceError("setting restart_required", config.Name, setErr)
	}

	tflog.Debug(ctx, fmt.Sprintf("Updated OIDC IDP configuration: %s (restart_required=%v)", config.Name, restart))

	return minioReadIdpOpenIdAfterWrite(ctx, d, meta)
}

func minioDeleteIdpOpenId(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	minioAdmin := meta.(*S3MinioClient).S3Admin
	cfgName := d.Id()

	tflog.Debug(ctx, fmt.Sprintf("Deleting OIDC IDP configuration: %s", cfgName))

	_, err := minioAdmin.DeleteIDPConfig(ctx, madmin.OpenidIDPCfg, cfgName)
	if err != nil {
		if isIDPConfigNotFound(err) {
			tflog.Warn(ctx, fmt.Sprintf("OIDC IDP configuration %s already removed", cfgName))
			d.SetId("")
			return nil
		}
		return NewResourceError("deleting OIDC IDP configuration", cfgName, err)
	}

	d.SetId("")
	tflog.Debug(ctx, fmt.Sprintf("Deleted OIDC IDP configuration: %s", cfgName))

	return nil
}

func buildIdpOpenIdCfgData(config *S3MinioIdpOpenId) string {
	var parts []string

	addParam := func(key, val string) {
		if val != "" {
			parts = append(parts, buildConfigParam(key, val))
		}
	}

	addParam("config_url", config.ConfigURL)
	addParam("client_id", config.ClientID)
	addParam("client_secret", config.ClientSecret)
	addParam("claim_name", config.ClaimName)
	addParam("claim_prefix", config.ClaimPrefix)
	addParam("scopes", config.Scopes)
	addParam("redirect_uri", config.RedirectURI)
	addParam("display_name", config.DisplayName)
	addParam("comment", config.Comment)
	addParam("role_policy", config.RolePolicy)

	if config.Enable {
		parts = append(parts, "enable=on")
	} else {
		parts = append(parts, "enable=off")
	}

	return strings.Join(parts, " ")
}

func idpCfgInfoToMap(info []madmin.IDPCfgInfo) map[string]string {
	m := make(map[string]string, len(info))
	for _, item := range info {
		if item.IsCfg {
			m[item.Key] = item.Value
		}
	}
	return m
}

func isIDPConfigNotFound(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "not found") ||
		strings.Contains(msg, "does not exist") ||
		strings.Contains(msg, "no such")
}
