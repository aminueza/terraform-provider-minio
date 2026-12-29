package minio

import (
	"context"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/action"
	"github.com/hashicorp/terraform-plugin-framework/action/schema"
	"github.com/minio/madmin-go/v4"
)

func NewServiceStopAction() action.Action {
	return &serviceControlAction{operation: "stop"}
}

func NewServiceFreezeAction() action.Action {
	return &serviceControlAction{operation: "freeze"}
}

func NewServiceUnfreezeAction() action.Action {
	return &serviceControlAction{operation: "unfreeze"}
}

func (a *serviceControlAction) Metadata(_ context.Context, req action.MetadataRequest, resp *action.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_service_" + a.operation
}

func (a *serviceControlAction) Schema(_ context.Context, _ action.SchemaRequest, resp *action.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: serviceControlActionDescription(a.operation),
		Attributes: map[string]schema.Attribute{
			"timeout": schema.StringAttribute{
				Optional:    true,
				Description: "How long to wait for the operation, as a Go duration such as `5m`. Defaults to `5m`.",
			},
		},
	}
}

func (a *serviceControlAction) Configure(_ context.Context, req action.ConfigureRequest, resp *action.ConfigureResponse) {
	a.config = actionProviderConfig(req, &resp.Diagnostics)
}

func (a *serviceControlAction) ValidateConfig(ctx context.Context, req action.ValidateConfigRequest, resp *action.ValidateConfigResponse) {
	var model serviceControlActionModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}
	validateActionTimeout(model.Timeout, &resp.Diagnostics)
}

func (a *serviceControlAction) Invoke(ctx context.Context, req action.InvokeRequest, resp *action.InvokeResponse) {
	var what, nothingDone, progress, failureSummary, successMessage string
	switch a.operation {
	case "stop":
		what = "stops the MinIO server"
		nothingDone = "Nothing was stopped."
		progress = "Stopping the MinIO server"
		failureSummary = "Stopping the MinIO server"
		successMessage = "Stop requested; MinIO is shutting down"
	case "freeze":
		what = "freezes the MinIO server"
		nothingDone = "Nothing was frozen."
		progress = "Freezing the MinIO server"
		failureSummary = "Freezing the MinIO server"
		successMessage = "MinIO cluster frozen; all S3 API calls are suspended"
	case "unfreeze":
		what = "unfreezes the MinIO server"
		nothingDone = "Nothing was unfrozen."
		progress = "Unfreezing the MinIO server"
		failureSummary = "Unfreezing the MinIO server"
		successMessage = "MinIO cluster unfrozen; S3 API calls are resumed"
	default:
		resp.Diagnostics.AddError("Unsupported service action", fmt.Sprintf("Unsupported service operation %q.", a.operation))
		return
	}

	var model serviceControlActionModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &model)...)
	if resp.Diagnostics.HasError() {
		return
	}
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

	if !requireMinioAdminAPI(ctx, admin, a.config.S3HostPort, "minio_service_"+a.operation, what, nothingDone, &resp.Diagnostics) {
		return
	}

	resp.SendProgress(action.InvokeProgressEvent{Message: progress})
	result, err := admin.ServiceAction(ctx, madmin.ServiceActionOpts{Action: madmin.ServiceAction(a.operation)})
	if err != nil {
		resp.Diagnostics.AddError(failureSummary, err.Error())
		return
	}
	var nodeErrors []string
	for _, node := range result.Results {
		if node.Err != "" {
			nodeErrors = append(nodeErrors, fmt.Sprintf("node %s: %s", node.Host, node.Err))
		}
	}
	if len(nodeErrors) > 0 {
		resp.Diagnostics.AddError(failureSummary, "one or more MinIO nodes failed; the other nodes were changed. Do not retry without checking node state: "+strings.Join(nodeErrors, "; "))
		return
	}
	resp.SendProgress(action.InvokeProgressEvent{Message: successMessage})
}

func serviceControlActionDescription(operation string) string {
	switch operation {
	case "stop":
		return "Stops the MinIO server. The server does not restart on its own; start it out-of-band before using Terraform again."
	case "freeze":
		return "Freezes the MinIO server, suspending all incoming S3 API calls. Use the unfreeze action to resume them."
	case "unfreeze":
		return "Resumes S3 API calls after the MinIO server was frozen."
	default:
		return "Controls the MinIO server."
	}
}
