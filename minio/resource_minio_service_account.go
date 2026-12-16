package minio

import (
	"context"
	"fmt"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"strings"
	"time"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
	"github.com/minio/madmin-go/v4"
)

func resourceMinioServiceAccount() *schema.Resource {
	return &schema.Resource{
		CreateContext: minioCreateServiceAccount,
		ReadContext:   minioReadServiceAccount,
		UpdateContext: minioUpdateServiceAccount,
		DeleteContext: minioDeleteServiceAccount,
		Importer: &schema.ResourceImporter{
			StateContext: schema.ImportStatePassthroughWithIdentity("access_key"),
		},
		Identity: stringResourceIdentity("access_key", "Access key of the service account"),

		Schema: map[string]*schema.Schema{
			"target_user": {
				Type:        schema.TypeString,
				Description: "User the service account will be created for",
				Required:    true,
				ForceNew:    true,
			},
			"disable_user": {
				Type:        schema.TypeBool,
				Description: "Disable service account",
				Optional:    true,
				Default:     false,
			},
			"update_secret": {
				Type:        schema.TypeBool,
				Description: "rotate secret key",
				Optional:    true,
				Default:     false,
				ConflictsWith: []string{
					"secret_key_wo",
					"secret_key_wo_version",
				},
			},
			"status": {
				Type:     schema.TypeString,
				Computed: true,
			},
			"secret_key": {
				Type:        schema.TypeString,
				Description: "secret key of service account",
				Computed:    true,
				Sensitive:   true,
			},
			"secret_key_wo": {
				Type:        schema.TypeString,
				Description: "write-only secret key of service account",
				Optional:    true,
				WriteOnly:   true,
				Sensitive:   true,
				RequiredWith: []string{
					"secret_key_wo_version",
				},
				ConflictsWith: []string{
					"update_secret",
				},
			},
			"secret_key_wo_version": {
				Type:     schema.TypeInt,
				Optional: true,
				RequiredWith: []string{
					"secret_key_wo",
				},
				ConflictsWith: []string{
					"update_secret",
				},
				ValidateFunc: validation.IntAtLeast(1),
				Description:  "Version identifier for secret_key_wo. Change this value to trigger secret key rotation when using secret_key_wo.",
			},
			"access_key": {
				Type:        schema.TypeString,
				Description: "access key of service account",
				Computed:    true,
			},
			"policy": {
				Type:             schema.TypeString,
				Description:      "policy of service account as encoded JSON string",
				Optional:         true,
				ValidateFunc:     validateIAMPolicyJSON,
				DiffSuppressFunc: suppressEquivalentAwsPolicyDiffs,
			},
			"name": {
				Type:             schema.TypeString,
				Description:      "Name of service account (32 bytes max), can't be cleared once set",
				Optional:         true,
				DiffSuppressFunc: stringChangedToEmpty,
				ValidateDiagFunc: validation.ToDiagFunc(validation.StringLenBetween(1, 32)),
			},
			"description": {
				Type:             schema.TypeString,
				Description:      "Description of service account (256 bytes max), can't be cleared once set",
				Optional:         true,
				DiffSuppressFunc: stringChangedToEmpty,
				ValidateDiagFunc: validation.ToDiagFunc(validation.StringLenBetween(1, 256)),
			},
			"expiration": {
				Type:             schema.TypeString,
				Description:      "Expiration of service account in RFC3339 format. Must be between NOW+15min & NOW+365d. If not set, the service account will not expire.",
				Optional:         true,
				ValidateDiagFunc: validateExpiration,
				DiffSuppressFunc: suppressTimeDiffs,
			},
		},
	}
}

func minioCreateServiceAccount(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {

	serviceAccountConfig := ServiceAccountConfig(d, meta)

	var err error
	targetUser := serviceAccountConfig.MinioTargetUser
	policy := serviceAccountConfig.MinioSAPolicy
	secretWO, hasSecretWO, err := getWriteOnlyStringAt(d, cty.GetAttrPath("secret_key_wo"), "secret_key_wo")
	if err != nil {
		return NewResourceError("retrieving secret_key_wo", targetUser, err)
	}

	var expirationPtr *time.Time
	if serviceAccountConfig.MinioExpiration != "" {
		expiration, err := time.Parse(time.RFC3339, serviceAccountConfig.MinioExpiration)
		if err != nil {
			return NewResourceError("parsing expiration", serviceAccountConfig.MinioExpiration, err)
		}
		expirationPtr = &expiration
	}

	addReq := madmin.AddServiceAccountReq{
		Policy:      processServiceAccountPolicy(policy),
		TargetUser:  targetUser,
		Name:        serviceAccountConfig.MinioName,
		Description: serviceAccountConfig.MinioDescription,
		Expiration:  expirationPtr,
	}

	serviceAccount, err := serviceAccountConfig.MinioAdmin.AddServiceAccount(ctx, addReq)
	if err != nil {
		return NewResourceError("creating service account", targetUser, err)
	}
	accessKey := serviceAccount.AccessKey
	secretKey := serviceAccount.SecretKey

	d.SetId(accessKey)
	if diags := setStringResourceIdentity(d, "access_key", accessKey); diags != nil {
		return diags
	}
	if diags := setResourceField(d, "access_key", accessKey, accessKey); diags != nil {
		return diags
	}
	storedSecret := secretKey
	if hasSecretWO {
		err = serviceAccountConfig.MinioAdmin.UpdateServiceAccount(ctx, accessKey, madmin.UpdateServiceAccountReq{NewSecretKey: secretWO})
		if err != nil {
			return NewResourceError("updating service account secret", accessKey, err)
		}
		storedSecret = ""
	}
	if diags := setResourceField(d, "secret_key", storedSecret, accessKey); diags != nil {
		return diags
	}

	if serviceAccountConfig.MinioDisableUser {
		err = serviceAccountConfig.MinioAdmin.UpdateServiceAccount(ctx, accessKey, madmin.UpdateServiceAccountReq{NewStatus: "off"})
		if err != nil {
			return NewResourceError("disabling service account", d.Id(), err)
		}
	}

	return minioReadServiceAccount(ctx, d, meta)
}

func minioUpdateServiceAccount(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {

	serviceAccountConfig := ServiceAccountConfig(d, meta)
	policy := serviceAccountConfig.MinioSAPolicy

	wantedStatus := "on"
	var err error

	if serviceAccountConfig.MinioDisableUser {
		wantedStatus = "off"
	}

	serviceAccountServerInfo, err := serviceAccountConfig.MinioAdmin.InfoServiceAccount(ctx, serviceAccountConfig.MinioAccessKey)
	if err != nil {
		return NewResourceError("disabling service account", d.Id(), err)
	}
	if serviceAccountServerInfo.AccountStatus != wantedStatus {
		err := serviceAccountConfig.MinioAdmin.UpdateServiceAccount(ctx, serviceAccountConfig.MinioAccessKey, madmin.UpdateServiceAccountReq{
			NewStatus: wantedStatus,
			NewPolicy: processServiceAccountPolicy(policy),
		})
		if err != nil {
			return NewResourceError("disabling service account", d.Id(), err)
		}
	}

	wantedSecret := serviceAccountConfig.MinioSecretKey
	secretWO, hasSecretWO, err := getWriteOnlyStringAt(d, cty.GetAttrPath("secret_key_wo"), "secret_key_wo")
	if err != nil {
		return NewResourceError("retrieving secret_key_wo", d.Id(), err)
	}
	if hasSecretWO {
		wantedSecret = secretWO
	}
	_, hasSecretWOVersion := d.GetOk("secret_key_wo_version")
	hasSecretWOChange := d.HasChange("secret_key_wo_version") && hasSecretWOVersion
	if serviceAccountConfig.MinioUpdateKey {
		if secretKey, err := generateSecretAccessKey(); err != nil {
			return NewResourceError("generating service account secret key", d.Id(), err)
		} else {
			wantedSecret = secretKey
		}
	}

	if hasSecretWOChange && !hasSecretWO {
		return NewResourceError("updating service account secret", d.Id(), fmt.Errorf("secret_key_wo must be provided when secret_key_wo_version changes"))
	}

	if d.HasChange("secret_key") || hasSecretWOChange || serviceAccountConfig.MinioSecretKey != wantedSecret {
		err := serviceAccountConfig.MinioAdmin.UpdateServiceAccount(ctx, d.Id(), madmin.UpdateServiceAccountReq{
			NewSecretKey: wantedSecret,
			NewPolicy:    processServiceAccountPolicy(policy),
		})
		if err != nil {
			return NewResourceError("updating service account key", d.Id(), err)
		}

		storedSecret := wantedSecret
		if hasSecretWO {
			storedSecret = ""
		}
		if diags := setResourceField(d, "secret_key", storedSecret, d.Id()); diags != nil {
			return diags
		}
	}

	if d.HasChange("policy") {
		err := serviceAccountConfig.MinioAdmin.UpdateServiceAccount(ctx, d.Id(), madmin.UpdateServiceAccountReq{
			NewPolicy: processServiceAccountPolicy(policy),
		})
		if err != nil {
			return NewResourceError("updating service account policy", d.Id(), err)
		}

		if diags := setResourceField(d, "policy", policy, d.Id()); diags != nil {
			return diags
		}
	}

	if d.HasChange("name") {
		if serviceAccountConfig.MinioName == "" {
			return NewResourceError("Minio does not support removing service account names", d.Id(), serviceAccountConfig.MinioName)
		}
		err := serviceAccountConfig.MinioAdmin.UpdateServiceAccount(ctx, d.Id(), madmin.UpdateServiceAccountReq{
			NewName:   serviceAccountConfig.MinioName,
			NewPolicy: processServiceAccountPolicy(policy),
		})
		if err != nil {
			return NewResourceError("updating service account name", d.Id(), err)
		}
	}

	if d.HasChange("description") {
		if serviceAccountConfig.MinioDescription == "" {
			return NewResourceError("Minio does not support removing service account descriptions", d.Id(), serviceAccountConfig.MinioDescription)
		}
		err := serviceAccountConfig.MinioAdmin.UpdateServiceAccount(ctx, d.Id(), madmin.UpdateServiceAccountReq{
			NewDescription: serviceAccountConfig.MinioDescription,
			NewPolicy:      processServiceAccountPolicy(policy),
		})
		if err != nil {
			return NewResourceError("updating service account description", d.Id(), err)
		}
	}

	if d.HasChange("expiration") {
		var expirationPtr *time.Time
		if serviceAccountConfig.MinioExpiration != "" {
			expiration, err := time.Parse(time.RFC3339, serviceAccountConfig.MinioExpiration)
			if err != nil {
				return NewResourceError("parsing service account expiration", d.Id(), err)
			}
			expirationPtr = &expiration
		}
		err = serviceAccountConfig.MinioAdmin.UpdateServiceAccount(ctx, d.Id(), madmin.UpdateServiceAccountReq{
			NewExpiration: expirationPtr,
			NewPolicy:     processServiceAccountPolicy(policy),
		})
		if err != nil {
			return NewResourceError("updating service account expiration", d.Id(), err)
		}
	}

	return minioReadServiceAccount(ctx, d, meta)
}

func minioReadServiceAccount(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {
	serviceAccountConfig := ServiceAccountConfig(d, meta)

	output, err := serviceAccountConfig.MinioAdmin.InfoServiceAccount(ctx, d.Id())
	if err != nil && err.Error() == "The specified service account is not found (Specified service account does not exist)" {
		d.SetId("")
		return nil
	}
	if err != nil {
		return NewResourceError("reading service account", d.Id(), err)
	}

	tflog.Debug(ctx, fmt.Sprintf("(%v)", output))

	if diags := setStringResourceIdentity(d, "access_key", d.Id()); diags != nil {
		return diags
	}

	if _, ok := d.GetOk("access_key"); !ok {
		if diags := setResourceField(d, "access_key", d.Id(), d.Id()); diags != nil {
			return diags
		}
	}

	if err := d.Set("status", output.AccountStatus); err != nil {
		return NewResourceError("reading service account", d.Id(), err)
	}

	if diags := setResourceField(d, "disable_user", output.AccountStatus == "off", d.Id()); diags != nil {
		return diags
	}

	targetUser := parseUserFromParentUser(output.ParentUser)
	if err := d.Set("target_user", targetUser); err != nil {
		return NewResourceError("reading service account", d.Id(), err)
	}

	if !output.ImpliedPolicy {
		if diags := setResourceField(d, "policy", output.Policy, d.Id()); diags != nil {
			return diags
		}
	}

	if err := d.Set("name", output.Name); err != nil {
		return NewResourceError("reading service account", d.Id(), err)
	}
	if err := d.Set("description", output.Description); err != nil {
		return NewResourceError("reading service account", d.Id(), err)
	}

	var expiration string
	if output.Expiration != nil {
		expiration = output.Expiration.Format(time.RFC3339)
	}
	if err := d.Set("expiration", expiration); err != nil {
		return NewResourceError("reading service account", d.Id(), err)
	}

	return nil
}

func minioDeleteServiceAccount(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {

	serviceAccountConfig := ServiceAccountConfig(d, meta)

	err := deleteMinioServiceAccount(ctx, serviceAccountConfig)
	if err != nil {
		return NewResourceError("deleting service account", d.Id(), err)
	}

	d.SetId("")

	return nil
}

func deleteMinioServiceAccount(ctx context.Context, serviceAccountConfig *S3MinioServiceAccountConfig) (err error) {
	tflog.Debug(ctx, "Deleting service account", map[string]interface{}{"access_key": serviceAccountConfig.MinioAccessKey})
	err = serviceAccountConfig.MinioAdmin.DeleteServiceAccount(ctx, serviceAccountConfig.MinioAccessKey)
	if err == nil {
		return
	}

	serviceAccountList, err := serviceAccountConfig.MinioAdmin.ListServiceAccounts(ctx, serviceAccountConfig.MinioTargetUser)
	if err != nil {
		return
	}

	for _, account := range serviceAccountList.Accounts {
		if account.AccessKey == serviceAccountConfig.MinioAccessKey {
			err = fmt.Errorf("service account %s not deleted", serviceAccountConfig.MinioAccessKey)
			return
		}
	}

	return
}

func processServiceAccountPolicy(policy string) []byte {
	if len(policy) == 0 {
		emptyPolicy := "{\n\"Version\": \"\",\n\"Statement\": null\n}"
		return []byte(emptyPolicy)
	}
	return []byte(policy)
}

// Handle LDAP responses in ParentUser struct
func parseUserFromParentUser(parentUser string) string {
	user := parentUser

	// Iterate through comma-separated chunks, will be ignored if not LDAP
	for _, ldapSection := range strings.Split(parentUser, ",") {
		splitSection := strings.Split(ldapSection, "=")
		if len(splitSection) == 2 && strings.ToLower(strings.TrimSpace(splitSection[0])) == "cn" {
			return strings.TrimSpace(splitSection[1])
		}
	}

	return user
}

func stringChangedToEmpty(k, oldValue, newValue string, d *schema.ResourceData) bool {
	return oldValue != "" && newValue == ""
}

func suppressTimeDiffs(k, old, new string, d *schema.ResourceData) bool {
	if old == "" && new == "" {
		return true
	}
	if old == "" || new == "" {
		return false
	}
	old_exp, err := time.Parse(time.RFC3339, old)
	if err != nil {
		return false
	}
	new_exp, err := time.Parse(time.RFC3339, new)
	if err != nil {
		return false
	}
	return old_exp.Equal(new_exp)
}

func validateExpiration(val any, p cty.Path) diag.Diagnostics {
	var diags diag.Diagnostics
	value := val.(string)
	if value == "" {
		return diags
	}
	expiration, err := time.Parse(time.RFC3339, value)
	if err != nil {
		diags = append(diags, diag.Diagnostic{
			Severity: diag.Error,
			Summary:  "Invalid expiration",
			Detail:   fmt.Sprintf("%q cannot be parsed as RFC3339 Timestamp Format", value),
		})
		return diags
	}
	key_duration := time.Until(expiration)
	if key_duration < 15*time.Minute || key_duration > 365*24*60*time.Minute {
		diags = append(diags, diag.Diagnostic{
			Severity: diag.Error,
			Summary:  "Invalid expiration",
			Detail:   "Expiration must between 15 minutes and 365 days in the future",
		})
	}
	return diags
}
