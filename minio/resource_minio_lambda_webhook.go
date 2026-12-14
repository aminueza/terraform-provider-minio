package minio

import (
	"strings"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
)

// lambda_webhook is not a dynamic subsystem (config.SubSystemsDynamic), so
// its targets behave like the notify_* ones: get-config-kv serves a new or
// changed target only after a restart and keeps serving a deleted one until
// the next restart. That is why the notify read gate applies here, and why
// Create cannot reject a target that is already on the server
// (rejectExistingDynamicTarget is only correct for dynamic subsystems).
func resourceMinioLambdaWebhook() *schema.Resource {
	nrc := notifyResourceConfig{
		subsystem:  "lambda_webhook",
		buildCfg:   buildLambdaWebhookCfg,
		readFields: readLambdaWebhookFields,
	}

	return &schema.Resource{
		Description: "Manages a MinIO lambda webhook target. MinIO calls the endpoint for S3 Object Lambda requests (GetObject with the lambdaArn parameter set to arn:minio:s3-object-lambda:<region>:<name>:webhook) and returns the endpoint's response instead of the stored object. " +
			"MinIO checks that the endpoint of every enabled lambda target answers when a lambda target is written. A new or changed target takes effect after a server restart.",
		CreateContext: notifyCreate(nrc),
		ReadContext:   notifyRead(nrc),
		UpdateContext: notifyUpdate(nrc),
		DeleteContext: notifyDelete(nrc),
		Importer:      &schema.ResourceImporter{StateContext: schema.ImportStatePassthroughContext},
		Schema: mergeSchemas(map[string]*schema.Schema{
			"name": {
				Type:         schema.TypeString,
				Required:     true,
				ForceNew:     true,
				ValidateFunc: validation.All(validation.StringIsNotWhiteSpace, validation.StringDoesNotContainAny(": \t")),
				Description:  "Target name, the <name> part of the target's ARN. It cannot contain ':' or whitespace, which would split the ARN and the config key.",
			},
			"enable": {
				Type:        schema.TypeBool,
				Optional:    true,
				Default:     true,
				Description: "Whether this lambda target is enabled. MinIO only checks the endpoint of an enabled target.",
			},
			"comment": {
				Type:        schema.TypeString,
				Optional:    true,
				Description: "Comment or description for this lambda target.",
			},
			"restart_required": {
				Type:        schema.TypeBool,
				Computed:    true,
				Description: "Indicates whether a MinIO server restart is required.",
			},
		}, map[string]*schema.Schema{
			"endpoint": {
				Type:         schema.TypeString,
				Required:     true,
				ValidateFunc: validation.IsURLWithHTTPorHTTPS,
				Description:  "HTTP(S) endpoint of the lambda function.",
			},
			"auth_token": {
				Type:        schema.TypeString,
				Optional:    true,
				Sensitive:   true,
				Description: "Authorization token for the endpoint. A single word is sent as `Bearer <token>`, a value of two words (such as `Basic <credentials>`) is sent as is. MinIO does not return this value on read.",
			},
			// RequiredWith keeps a cert-only configuration out of the plan,
			// as on minio_notify_webhook: MinIO rejects an enabled target
			// with only one of the pair (WebhookArgs.Validate).
			"client_cert": {
				Type:         schema.TypeString,
				Optional:     true,
				RequiredWith: []string{"client_key"},
				Description:  "Path, on the MinIO server, to the X.509 client certificate for mTLS authentication.",
			},
			"client_key": {
				Type:        schema.TypeString,
				Optional:    true,
				Sensitive:   true,
				Description: "Path, on the MinIO server, to the X.509 private key for mTLS authentication.",
			},
		}),
	}
}

func buildLambdaWebhookCfg(d *schema.ResourceData, _ interface{}) string {
	var parts []string
	notifyBuildCfgAddParam(&parts, "endpoint", d.Get("endpoint").(string))
	notifyBuildCfgClearableParam(&parts, d, "auth_token")
	notifyBuildCfgClearablePair(&parts, d, "client_cert", "client_key")
	notifyBuildCfgClearableParam(&parts, d, "comment")
	// d.Get, not getOptionalField: GetOk reads false as unset and would send
	// enable=on for a target the configuration disables.
	notifyBuildCfgAddBool(&parts, "enable", d.Get("enable").(bool))
	return strings.Join(parts, " ")
}

// readLambdaWebhookFields loads the keys the server prints. auth_token is a
// secret (HelpKV.Secret in internal/config/lambda/help.go) and is never
// printed while set, so the state keeps the configured value; client_key is
// only Sensitive there and is printed like client_cert.
func readLambdaWebhookFields(cfgMap map[string]string, d *schema.ResourceData) diag.Diagnostics {
	if diags := notifySetPresentStrings(d, cfgMap, "endpoint", "client_cert", "client_key", "comment"); diags != nil {
		return diags
	}
	// The server prints enable only when it is off (SubsysInfo.WriteTo).
	enabled := true
	if v, ok := cfgMap["enable"]; ok {
		enabled = v == "on"
	}
	return setResourceField(d, "enable", enabled, d.Id())
}
