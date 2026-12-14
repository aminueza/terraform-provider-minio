package minio

import (
	"context"
	"fmt"
	"github.com/hashicorp/terraform-plugin-log/tflog"
	"regexp"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-sdk/v2/diag"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/minio/madmin-go/v4"
)

var (
	LDAPGroupDistinguishedNamePattern = regexp.MustCompile(`^(?:((?:(?:CN|cn|OU|ou)=[^,]+,?)+),)+((?:(?:DC|dc)=[^,]+,?)+)$`)
	StaticGroupNamePattern            = regexp.MustCompile(`^[0-9A-Za-z=,.@\-_+]+$`)
)

func resourceMinioIAMGroup() *schema.Resource {
	return &schema.Resource{
		CreateContext: minioCreateGroup,
		ReadContext:   minioReadGroup,
		UpdateContext: minioUpdateGroup,
		DeleteContext: minioDeleteGroup,
		Importer: &schema.ResourceImporter{
			StateContext: schema.ImportStatePassthroughWithIdentity("name"),
		},
		Identity: stringResourceIdentity("name", "Name of the group"),

		Schema: map[string]*schema.Schema{
			"name": {
				Type:         schema.TypeString,
				Description:  "Name of the group. MinIO has no rename operation, so changing this forces a new group to be created.",
				Required:     true,
				ForceNew:     true,
				ValidateFunc: validateMinioIamGroupName,
			},
			"force_destroy": {
				Type:        schema.TypeBool,
				Description: "Delete group even if it has non-Terraform-managed members",
				Optional:    true,
				Default:     false,
			},
			"group_name": {
				Type:        schema.TypeString,
				Description: "The name of the group.",
				Computed:    true,
			},
			"disable_group": {
				Type:        schema.TypeBool,
				Description: "Disable group",
				Optional:    true,
				Default:     false,
			},
		},
	}
}

var iamGroupCreateLock = NewMutexKV()

func minioCreateGroup(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {

	iamGroupConfig := IAMGroupConfig(d, meta)
	groupName := iamGroupConfig.MinioIAMName

	iamGroupCreateLock.Lock(groupName)
	defer iamGroupCreateLock.Unlock(groupName)

	// UpdateGroupMembers on MinIO creates or updates a group, so an existing
	// disabled group or one with members would have its status overwritten.
	_, err := iamGroupConfig.MinioAdmin.GetGroupDescription(ctx, groupName)
	if err == nil {
		return NewResourceError("creating group", groupName, alreadyExistsError("minio_iam_group", groupName, groupName))
	}
	if !isMissingGroupError(err) {
		return NewResourceError("checking for existing IAM group", groupName, err)
	}

	groupAddRemove := madmin.GroupAddRemove{
		Group:    groupName,
		Members:  []string{},
		IsRemove: false,
	}

	err = iamGroupConfig.MinioAdmin.UpdateGroupMembers(ctx, groupAddRemove)
	if err != nil {
		return NewResourceError("creating group", groupName, err)
	}

	// Record the ID before any further call: the group exists on the server
	// now, and a later failure must leave a tainted resource in state rather
	// than a group Terraform never recorded, which the next create would
	// reject as "already exists".
	d.SetId(groupName)
	if diags := setStringResourceIdentity(d, "name", groupName); diags != nil {
		return diags
	}

	err = minioStatusGroup(ctx, d, meta)
	if err != nil {
		return NewResourceError("updating IAM group", groupName, err)
	}

	return minioReadGroup(ctx, d, meta)
}

func minioUpdateGroup(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {

	err := minioStatusGroup(ctx, d, meta)
	if err != nil {
		return NewResourceError("updating IAM group", d.Id(), err)
	}

	return minioReadGroup(ctx, d, meta)
}

func minioReadGroup(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {

	iamGroupConfig := IAMGroupConfig(d, meta)

	output, err := iamGroupConfig.MinioAdmin.GetGroupDescription(ctx, d.Id())
	if err != nil {
		if isMissingGroupError(err) {
			tflog.Warn(ctx, fmt.Sprintf("No IAM group by name (%s) found, removing from state", d.Id()))
			d.SetId("")
			return nil
		}
		return NewResourceError("reading IAM group", d.Id(), err)
	}

	tflog.Warn(ctx, fmt.Sprintf("(%v)", output))

	if diags := setStringResourceIdentity(d, "name", d.Id()); diags != nil {
		return diags
	}

	if d.Get("name").(string) == "" {
		if err := d.Set("name", output.Name); err != nil {
			return NewResourceError("reading IAM group", d.Id(), err)
		}
	}

	if err := d.Set("group_name", output.Name); err != nil {
		return NewResourceError("reading IAM group", d.Id(), err)
	}

	if err := d.Set("disable_group", output.Status == string(madmin.GroupDisabled)); err != nil {
		return NewResourceError("reading IAM group", d.Id(), err)
	}

	return nil
}

func minioDeleteGroup(ctx context.Context, d *schema.ResourceData, meta interface{}) diag.Diagnostics {

	iamGroupConfig := IAMGroupConfig(d, meta)

	tflog.Debug(ctx, fmt.Sprintf("Checking if IAM Group %s is empty:", d.Id()))
	groupDesc, err := iamGroupConfig.MinioAdmin.GetGroupDescription(ctx, d.Id())
	if err != nil {
		if strings.Contains(err.Error(), "not exist") {
			tflog.Warn(ctx, fmt.Sprintf("No IAM group by name (%s) found, removing from state", d.Id()))
			d.SetId("")
			return nil
		}
		return NewResourceError("reading IAM group", d.Id(), err)
	}

	if groupDesc.Name == "" {
		return nil
	}

	//Group must be empty to be deleted
	if len(groupDesc.Members) != 0 {
		if iamGroupConfig.MinioForceDestroy {
			//force to delete group even if group isn't empty
			if err := deleteMinioGroup(ctx, iamGroupConfig, d.Id(), groupDesc.Members); err != nil {
				return NewResourceError("removing IAM group members", d.Id(), err)
			}
		} else {
			members, err := waitForGroupMembersToClear(ctx, func(ctx context.Context) ([]string, error) {
				desc, err := iamGroupConfig.MinioAdmin.GetGroupDescription(ctx, d.Id())
				if err != nil {
					return nil, err
				}
				return desc.Members, nil
			}, groupDrainAttempts, groupDrainDelay)
			if err != nil {
				return NewResourceError("reading IAM group members", d.Id(), err)
			}
			if len(members) != 0 {
				return NewResourceError("deleting IAM group", d.Id(),
					fmt.Errorf("group still has %d member(s); set force_destroy = true to delete a group with members", len(members)))
			}
		}
	}

	if err := deleteMinioGroup(ctx, iamGroupConfig, d.Id(), []string{}); err != nil {
		return NewResourceError("deleting IAM group", d.Id(), err)
	}

	if err := confirmGroupRemoved(ctx, iamGroupConfig, d.Id(), groupDrainAttempts, groupDrainDelay); err != nil {
		return NewResourceError("deleting IAM group", d.Id(), err)
	}

	return nil
}

// confirmGroupRemoved re-reads the group after the removal call and removes it
// again while MinIO still lists it. CI saw a group answer a successful removal
// and then stay listed for more than six seconds, which left the old group of a
// replacement behind while Terraform recorded it as destroyed (see #1218). A
// group that is still listed after every attempt fails the delete instead of
// being dropped from state.
func confirmGroupRemoved(ctx context.Context, iamGroupConfig *S3MinioIAMGroupConfig, group string, attempts int, delay time.Duration) error {
	for attempt := 1; ; attempt++ {
		_, err := iamGroupConfig.MinioAdmin.GetGroupDescription(ctx, group)
		if err != nil {
			if strings.Contains(err.Error(), "not exist") {
				return nil
			}
			return fmt.Errorf("checking that the group was removed: %w", err)
		}
		if attempt == attempts {
			return fmt.Errorf("group %s is still listed after %d removals", group, attempts)
		}

		tflog.Warn(ctx, "IAM group is still listed after its removal; removing it again", map[string]interface{}{"name": group, "attempt": attempt})
		if err := deleteMinioGroup(ctx, iamGroupConfig, group, []string{}); err != nil && !strings.Contains(err.Error(), "not exist") {
			return fmt.Errorf("removing the group again: %w", err)
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
}

// MinIO keeps serving a group's old member list for a short while after a
// minio_iam_group_membership removes them, and a group can only be deleted
// while it is empty. Re-read the membership for a few seconds so the delete
// doesn't give up on a list that is merely stale.
const (
	groupDrainAttempts = 6
	groupDrainDelay    = time.Second
)

// waitForGroupMembersToClear re-reads a group's members until the list comes
// back empty, and returns the last list it saw.
func waitForGroupMembersToClear(ctx context.Context, members func(context.Context) ([]string, error), attempts int, delay time.Duration) ([]string, error) {
	var last []string

	for attempt := 0; attempt < attempts; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return last, ctx.Err()
			case <-time.After(delay):
			}
		}

		current, err := members(ctx)
		if err != nil {
			return last, err
		}
		if len(current) == 0 {
			return nil, nil
		}
		last = current
	}

	return last, nil
}

func minioStatusGroup(ctx context.Context, d *schema.ResourceData, meta interface{}) error {

	var minioGroupStatus madmin.GroupStatus

	iamGroupConfig := IAMGroupConfig(d, meta)

	tflog.Debug(ctx, "Disabling IAM group", map[string]interface{}{"name": iamGroupConfig.MinioIAMName})

	if iamGroupConfig.MinioDisableGroup {
		minioGroupStatus = madmin.GroupDisabled
	} else {
		minioGroupStatus = madmin.GroupEnabled
	}

	err := iamGroupConfig.MinioAdmin.SetGroupStatus(ctx, iamGroupConfig.MinioIAMName, minioGroupStatus)

	if err != nil {
		return fmt.Errorf("error while enabling or disabling IAM Group %s: %s", d.Id(), err)
	}

	return nil
}

func deleteMinioGroup(ctx context.Context, iamGroupConfig *S3MinioIAMGroupConfig, group string, members []string) error {

	tflog.Debug(ctx, "Deleting IAM group", map[string]interface{}{"name": group})
	return iamGroupConfig.MinioAdmin.UpdateGroupMembers(ctx, madmin.GroupAddRemove{
		Group:    group,
		Members:  members,
		IsRemove: true,
	})
}

func validateMinioIamGroupName(v interface{}, k string) (ws []string, errors []error) {
	value := v.(string)
	if !StaticGroupNamePattern.MatchString(value) && !LDAPGroupDistinguishedNamePattern.MatchString(value) {
		errors = append(errors, fmt.Errorf(
			"only alphanumeric characters, hyphens, underscores, commas, periods, @ symbols, plus and equals signs allowed or a valid LDAP Distinguished Name (DN) in %q: %q",
			k, value))
	}
	return
}
