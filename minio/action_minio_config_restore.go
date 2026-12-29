package minio

import (
	"context"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/action/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
)

func NewConfigRestoreAction() action.Action {
	return &configRestoreAction{}
}

func (a *configRestoreAction) Metadata(_ context.Context, req action.MetadataRequest, resp *action.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_config_restore"
}

func (a *configRestoreAction) Schema(_ context.Context, _ action.SchemaRequest, resp *action.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Restores MinIO configuration from a previous point in history. MinIO saves the restored configuration without applying it to the running server, so it takes effect only after a server restart, for example with the minio_service_restart action.",
		Attributes: map[string]schema.Attribute{
			"restore_id": schema.StringAttribute{
				Required:    true,
				Description: "The config history restore ID to restore. Use the minio_config_history data source to list available restore points.",
			},
			"timeout": schema.StringAttribute{
				Optional:    true,
				Description: "How long to wait for the restore, as a Go duration such as `5m`. Defaults to `5m`.",
			},
		},
	}
}

func (a *configRestoreAction) Configure(_ context.Context, req action.ConfigureRequest, resp *action.ConfigureResponse) {
	a.config = actionProviderConfig(req, &resp.Diagnostics)
}

func (a *configRestoreAction) ValidateConfig(ctx context.Context, req action.ValidateConfigRequest, resp *action.ValidateConfigResponse) {
	var model configRestoreActionModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !model.RestoreID.IsNull() && !model.RestoreID.IsUnknown() && strings.TrimSpace(model.RestoreID.ValueString()) == "" {
		resp.Diagnostics.AddAttributeError(path.Root("restore_id"), "Invalid restore ID", "restore_id must not be blank")
	}
	validateActionTimeout(model.Timeout, &resp.Diagnostics)
}

func (a *configRestoreAction) Invoke(ctx context.Context, req action.InvokeRequest, resp *action.InvokeResponse) {
	var model configRestoreActionModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if model.RestoreID.IsNull() || model.RestoreID.IsUnknown() || strings.TrimSpace(model.RestoreID.ValueString()) == "" {
		resp.Diagnostics.AddError("Invalid restore ID", "restore_id must be a known, non-blank string")
		return
	}
	restoreID := model.RestoreID.ValueString()
	timeout, ok := actionTimeout(model.Timeout, defaultActionTimeout, &resp.Diagnostics)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	client := actionClient(ctx, a.config, &resp.Diagnostics)
	if client == nil {
		return
	}
	admin := client.S3Admin

	if !requireMinioAdminAPI(ctx, admin, a.config.S3HostPort, "minio_config_restore", "restores MinIO configuration", "No configuration was restored.", &resp.Diagnostics) {
		return
	}

	resp.SendProgress(action.InvokeProgressEvent{Message: "Restoring MinIO configuration from " + restoreID})
	if err := admin.RestoreConfigHistoryKV(ctx, restoreID); err != nil {
		resp.Diagnostics.AddError("Restoring MinIO configuration", err.Error())
		return
	}
	resp.SendProgress(action.InvokeProgressEvent{Message: "Restored MinIO configuration from " + restoreID})
}
