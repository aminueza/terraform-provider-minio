package minio

import (
	"context"
	"fmt"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"regexp"

	"github.com/hashicorp/go-cty/cty"
	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/validation"
	"github.com/minio/madmin-go/v4"
)

var (
	LDAPUserDistinguishedNamePattern = regexp.MustCompile(`^(?:((?:CN|cn)=([^,]*)),)+(?:((?:(?:CN|cn|OU|ou)=[^,]+,?)+),)+((?:(?:DC|dc)=[^,]+,?)+)$`)
	StaticUserNamePattern            = regexp.MustCompile(`^[0-9A-Za-z=,.@\-_+]+$`)
)

func resourceMinioIAMUser() *schema.Resource {
	return &schema.Resource{
		CreateContext: minioCreateUser,
		ReadContext:   minioReadUser,
		UpdateContext: minioUpdateUser,
		DeleteContext: minioDeleteUser,
		Importer: &schema.ResourceImporter{
			StateContext: schema.ImportStatePassthroughWithIdentity("name"),
		},
		Identity: stringResourceIdentity("name", "Name (access key) of the user"),

		Schema: map[string]*schema.Schema{
			"name": {
				Type:         schema.TypeString,
				Description:  "Name of the user",
				Required:     true,
				ValidateFunc: validateMinioIamUserName,
				ForceNew:     true,
			},
			"force_destroy": {
				Type:        schema.TypeBool,
				Description: "Delete user even if it has non-Terraform-managed IAM access keys",
				Optional:    true,
				Default:     false,
			},
			"disable_user": {
				Type:        schema.TypeBool,
				Description: "Disable user",
				Optional:    true,
				Default:     false,
			},
			"update_secret": {
				Type:        schema.TypeBool,
				Description: "Rotate Minio User Secret Key",
				Optional:    true,
				Default:     false,
			},
			"status": {
				Type:        schema.TypeString,
				Computed:    true,
				Description: "Status of the IAM user.",
			},
			"secret": {
				Type:      schema.TypeString,
				Computed:  true,
				Optional:  true,
				Sensitive: true,
				ConflictsWith: []string{
					"secret_wo",
					"secret_wo_version",
				},
				Description: "Secret key for the IAM user.",
			},
			"secret_wo": {
				Type:      schema.TypeString,
				Optional:  true,
				WriteOnly: true,
				Sensitive: true,
				RequiredWith: []string{
					"secret_wo_version",
				},
				ConflictsWith: []string{
					"secret",
				},
				Description: "Write-only secret key for the IAM user.",
			},
			"secret_wo_version": {
				Type:     schema.TypeInt,
				Optional: true,
				RequiredWith: []string{
					"secret_wo",
				},
				ConflictsWith: []string{
					"secret",
				},
				ValidateFunc: validation.IntAtLeast(1),
				Description:  "Version identifier for secret_wo. Change this value to trigger rotation when using secret_wo.",
			},
			"tags": tagsSchema(),
		},
	}
}

var iamUserCreateLock = NewMutexKV()

func minioCreateUser(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {

	iamUserConfig := IAMUserConfig(d, meta)

	var err error
	accessKey := iamUserConfig.MinioIAMName

	iamUserCreateLock.Lock(accessKey)
	defer iamUserCreateLock.Unlock(accessKey)

	// AddUser on MinIO is create-or-update, so an existing user would have its secret and status overwritten.
	_, err = iamUserConfig.MinioAdmin.GetUserInfo(ctx, accessKey)
	if err == nil {
		return NewResourceError("creating user", accessKey, fmt.Errorf(
			"minio_iam_user %q already exists. To manage it with Terraform, import it: terraform import minio_iam_user.<name> %s",
			accessKey, accessKey))
	}
	if !isNoSuchUserError(err) {
		return NewResourceError("checking for existing IAM user", accessKey, err)
	}

	secretKey := iamUserConfig.MinioSecret
	secretWO, hasSecretWO, err := getWriteOnlyStringAt(d, cty.GetAttrPath("secret_wo"), "secret_wo")
	if err != nil {
		return NewResourceError("retrieving secret_wo", accessKey, err)
	}
	if hasSecretWO {
		secretKey = secretWO
	}

	if secretKey == "" {
		if secretKey, err = generateSecretAccessKey(); err != nil {
			return NewResourceError("creating user", accessKey, err)
		}
	}

	err = iamUserConfig.MinioAdmin.AddUser(ctx, accessKey, secretKey)
	if err != nil {
		return NewResourceError("creating user", accessKey, err)
	}

	d.SetId(accessKey)
	if diags := setStringResourceIdentity(d, "name", accessKey); diags != nil {
		return diags
	}
	storedSecret := secretKey
	if hasSecretWO {
		storedSecret = ""
	}
	if diags := setResourceField(d, "secret", storedSecret, accessKey); diags != nil {
		return diags
	}

	if iamUserConfig.MinioDisableUser {
		err = iamUserConfig.MinioAdmin.SetUserStatus(ctx, accessKey, madmin.AccountDisabled)
		if err != nil {
			return NewResourceError("disabling IAM user", d.Id(), err)
		}
	}

	return minioReadUser(ctx, d, meta)
}

func minioUpdateUser(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {

	iamUserConfig := IAMUserConfig(d, meta)

	wantedStatus := madmin.AccountEnabled
	if iamUserConfig.MinioDisableUser {
		wantedStatus = madmin.AccountDisabled
	}

	userServerInfo, err := iamUserConfig.MinioAdmin.GetUserInfo(ctx, iamUserConfig.MinioIAMName)
	if err != nil {
		tflog.Debug(ctx, fmt.Sprintf("Failed to read current IAM user status for %q before update: %v", iamUserConfig.MinioIAMName, err))
	}
	if err != nil || userServerInfo.Status != wantedStatus {
		err := iamUserConfig.MinioAdmin.SetUserStatus(ctx, iamUserConfig.MinioIAMName, wantedStatus)
		if err != nil {
			return NewResourceError("disabling IAM user", d.Id(), err)
		}
	}

	wantedSecret := iamUserConfig.MinioSecret
	secretWO, hasSecretWO, err := getWriteOnlyStringAt(d, cty.GetAttrPath("secret_wo"), "secret_wo")
	if err != nil {
		return NewResourceError("retrieving secret_wo", d.Id(), err)
	}
	if hasSecretWO {
		wantedSecret = secretWO
	}
	_, hasSecretWOVersion := d.GetOk("secret_wo_version")
	hasSecretWOChange := d.HasChange("secret_wo_version") && hasSecretWOVersion
	if iamUserConfig.MinioUpdateKey {
		if secretKey, err := generateSecretAccessKey(); err != nil {
			return NewResourceError("generating IAM user secret key", d.Id(), err)
		} else {
			wantedSecret = secretKey
		}
	}

	if hasSecretWOChange && !hasSecretWO {
		return NewResourceError("updating IAM user secret", d.Id(), fmt.Errorf("secret_wo must be provided when secret_wo_version changes"))
	}

	if d.HasChange("secret") || hasSecretWOChange || iamUserConfig.MinioSecret != wantedSecret {
		err := iamUserConfig.MinioAdmin.SetUser(ctx, iamUserConfig.MinioIAMName, wantedSecret, wantedStatus)
		if err != nil {
			return NewResourceError("updating IAM user key", d.Id(), err)
		}
		storedSecret := wantedSecret
		if hasSecretWO {
			storedSecret = ""
		}
		if diags := setResourceField(d, "secret", storedSecret, d.Id()); diags != nil {
			return diags
		}
	}

	return minioReadUser(ctx, d, meta)
}

func minioReadUser(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {

	iamUserConfig := IAMUserConfig(d, meta)

	output, err := iamUserConfig.MinioAdmin.GetUserInfo(ctx, d.Id())

	if isNoSuchUserError(err) {
		tflog.Error(ctx, NewResourceErrorStr("unable to find user", d.Id(), err))
		d.SetId("")
		return nil
	}

	if err != nil {
		return NewResourceError("reading IAM user", d.Id(), err)
	}

	tflog.Warn(ctx, fmt.Sprintf("(%v)", output))

	if diags := setStringResourceIdentity(d, "name", d.Id()); diags != nil {
		return diags
	}

	if _, ok := d.GetOk("name"); !ok {
		if diags := setResourceField(d, "name", d.Id(), d.Id()); diags != nil {
			return diags
		}
	}

	if err := d.Set("status", string(output.Status)); err != nil {
		return NewResourceError("reading IAM user", d.Id(), err)
	}

	// disable_user is the attribute the configuration controls; status is only
	// computed. Surface the server status into disable_user so a status change
	// made outside Terraform shows up as a diff instead of silently drifting.
	if err := d.Set("disable_user", output.Status == madmin.AccountDisabled); err != nil {
		return NewResourceError("reading IAM user", d.Id(), err)
	}

	return nil
}

func minioDeleteUser(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {

	iamUserConfig := IAMUserConfig(d, meta)

	// IAM Users must be removed from all groups before they can be deleted
	if err := deleteMinioIamUserGroupMemberships(ctx, iamUserConfig); err != nil {
		if iamUserConfig.MinioForceDestroy {
			// Ignore errors when deleting group memberships, continue deleting user
		} else {
			return NewResourceError("removing IAM user group memberships", d.Id(), err)
		}
	}

	err := deleteMinioIamUser(ctx, iamUserConfig)
	if err != nil {
		return NewResourceError("deleting IAM user", d.Id(), err)
	}

	// Actively set resource as deleted as the update path might force a deletion via MinioForceDestroy
	d.SetId("")

	return nil
}

func validateMinioIamUserName(v interface{}, k string) (ws []string, errors []error) {
	value := v.(string)
	if !StaticUserNamePattern.MatchString(value) && !LDAPUserDistinguishedNamePattern.MatchString(value) {
		errors = append(errors, fmt.Errorf(
			"only alphanumeric characters, hyphens, underscores, commas, periods, @ symbols, plus and equals signs allowed or a valid LDAP Distinguished Name (DN) in %q: %q",
			k, value))
	}
	return
}

func deleteMinioIamUser(ctx context.Context, iamUserConfig *S3MinioIAMUserConfig) error {
	tflog.Debug(ctx, "Deleting IAM user", map[string]interface{}{"name": iamUserConfig.MinioIAMName})
	err := iamUserConfig.MinioAdmin.RemoveUser(ctx, iamUserConfig.MinioIAMName)
	if err != nil {
		return err
	}
	return nil
}

func deleteMinioIamUserGroupMemberships(ctx context.Context, iamUserConfig *S3MinioIAMUserConfig) error {

	userInfo, err := iamUserConfig.MinioAdmin.GetUserInfo(ctx, iamUserConfig.MinioIAMName)
	if err != nil {
		return err
	}

	groupsMemberOf := userInfo.MemberOf

	for _, groupMemberOf := range groupsMemberOf {

		tflog.Debug(ctx, fmt.Sprintf("Removing IAM User %s from IAM Group %s", iamUserConfig.MinioIAMName, groupMemberOf))
		groupAddRemove := madmin.GroupAddRemove{
			Group:    groupMemberOf,
			Members:  []string{iamUserConfig.MinioIAMName},
			IsRemove: true,
		}

		err := iamUserConfig.MinioAdmin.UpdateGroupMembers(ctx, groupAddRemove)
		if err != nil {
			return err
		}

	}

	return nil

}
