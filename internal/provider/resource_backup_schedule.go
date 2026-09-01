package provider

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hashicorp/terraform-plugin-framework-timetypes/timetypes"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/booldefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"

	"github.com/ydb-platform/terraform-provider-ydbcp/internal/client"
	pb "github.com/ydb-platform/ydbcp/pkg/proto/ydbcp/v1alpha1"
)

var (
	_ resource.Resource                = (*backupScheduleResource)(nil)
	_ resource.ResourceWithConfigure   = (*backupScheduleResource)(nil)
	_ resource.ResourceWithImportState = (*backupScheduleResource)(nil)
	_ resource.ResourceWithModifyPlan  = (*backupScheduleResource)(nil)
)

func NewBackupScheduleResource() resource.Resource {
	return &backupScheduleResource{}
}

type backupScheduleResource struct {
	client *client.Client
}

type backupScheduleModel struct {
	ID                     types.String         `tfsdk:"id"`
	ContainerID            types.String         `tfsdk:"container_id"`
	DatabaseName           types.String         `tfsdk:"database_name"`
	DatabaseEndpoint       types.String         `tfsdk:"database_endpoint"`
	Name                   types.String         `tfsdk:"name"`
	SourcePaths            types.List           `tfsdk:"source_paths"`
	SourcePathsToExclude   types.List           `tfsdk:"source_paths_to_exclude"`
	RootPath               types.String         `tfsdk:"root_path"`
	Crontab                types.String         `tfsdk:"crontab"`
	TTL                    timetypes.GoDuration `tfsdk:"ttl"`
	RecoveryPointObjective timetypes.GoDuration `tfsdk:"recovery_point_objective"`
	Enabled                types.Bool           `tfsdk:"enabled"`
	Status                 types.String         `tfsdk:"status"`
}

func (r *backupScheduleResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_backup_schedule"
}

func (r *backupScheduleResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Manages a YDBCP backup schedule for a YDB database. " +
			"Deleting the resource performs a soft delete on the YDBCP side (the schedule " +
			"is marked `DELETED` and stops firing, but its backups are kept until their own TTL expires).",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				MarkdownDescription: "Backup schedule ID (UUID).",
				Computed:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.UseStateForUnknown()},
			},
			"container_id": schema.StringAttribute{
				MarkdownDescription: "Container (on Nebius: project) the schedule and its backups belong to. Authorization is checked against it.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"database_name": schema.StringAttribute{
				MarkdownDescription: "Path of the YDB database to back up.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"database_endpoint": schema.StringAttribute{
				MarkdownDescription: "gRPC endpoint of the YDB database, e.g. `grpcs://host:2135`.",
				Required:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"name": schema.StringAttribute{
				MarkdownDescription: "Human-readable schedule name. Note: the YDBCP API cannot clear a name once set; removing this attribute keeps the last value.",
				Optional:            true,
				Computed:            true,
				Validators:          []validator.String{stringvalidator.LengthAtLeast(1)},
			},
			"source_paths": schema.ListAttribute{
				MarkdownDescription: "Paths included in the backup. Empty means the whole database.",
				ElementType:         types.StringType,
				Optional:            true,
			},
			"source_paths_to_exclude": schema.ListAttribute{
				MarkdownDescription: "Regular expressions for paths excluded from the backup.",
				ElementType:         types.StringType,
				Optional:            true,
			},
			"root_path": schema.StringAttribute{
				MarkdownDescription: "Root path (relative to the database root) for all backed-up objects. Requires the server to have the new paths format enabled. Cannot be changed after creation.",
				Optional:            true,
				PlanModifiers:       []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"crontab": schema.StringAttribute{
				MarkdownDescription: "Crontab expression defining when backups are taken, e.g. `0 3 * * *`. Evaluated in the YDBCP server's local time zone.",
				Required:            true,
			},
			"ttl": schema.StringAttribute{
				MarkdownDescription: "Time-to-live for backups created by this schedule, as a Go duration (e.g. `720h`). " +
					"If never set, backups do not expire. Changing it only affects future backups. " +
					"Note: the YDBCP API cannot clear a TTL once set; removing this attribute keeps the last value.",
				CustomType: timetypes.GoDurationType{},
				Optional:   true,
				Computed:   true,
				Validators: []validator.String{positiveDurationValidator{}},
			},
			"recovery_point_objective": schema.StringAttribute{
				MarkdownDescription: "Recovery point objective as a Go duration (e.g. `25h`). " +
					"If never set, the server defaults it to one cron period plus one hour at creation. " +
					"Removing this attribute keeps the last value.",
				CustomType: timetypes.GoDurationType{},
				Optional:   true,
				Computed:   true,
				Validators: []validator.String{positiveDurationValidator{}},
			},
			"enabled": schema.BoolAttribute{
				MarkdownDescription: "Whether the schedule is active. Re-enabling recomputes the next launch from the current time (missed windows are not backfilled).",
				Optional:            true,
				Computed:            true,
				Default:             booldefault.StaticBool(true),
			},
			"status": schema.StringAttribute{
				MarkdownDescription: "Current schedule status (`ACTIVE` or `INACTIVE`).",
				Computed:            true,
			},
		},
	}
}

func (r *backupScheduleResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	c, ok := req.ProviderData.(*client.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("expected *client.Client, got %T", req.ProviderData))
		return
	}
	r.client = c
}

// ModifyPlan marks status unknown when enabled changes, so the plan shows
// "(known after apply)" instead of the stale prior status.
func (r *backupScheduleResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() {
		return
	}
	var plan, state backupScheduleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !plan.Enabled.Equal(state.Enabled) {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("status"), types.StringUnknown())...)
	}
}

func (r *backupScheduleResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan backupScheduleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	wantDisabled := !plan.Enabled.IsNull() && !plan.Enabled.IsUnknown() && !plan.Enabled.ValueBool()

	settings, diags := expandScheduleSettings(ctx, plan)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	createReq := &pb.CreateBackupScheduleRequest{
		ContainerId:          plan.ContainerID.ValueString(),
		DatabaseName:         plan.DatabaseName.ValueString(),
		Endpoint:             plan.DatabaseEndpoint.ValueString(),
		SourcePaths:          expandStringList(ctx, plan.SourcePaths, &resp.Diagnostics),
		SourcePathsToExclude: expandStringList(ctx, plan.SourcePathsToExclude, &resp.Diagnostics),
		ScheduleName:         plan.Name.ValueString(),
		ScheduleSettings:     settings,
		RootPath:             plan.RootPath.ValueString(),
	}
	if resp.Diagnostics.HasError() {
		return
	}

	created, err := r.client.BackupSchedule.CreateBackupSchedule(ctx, createReq)
	if err != nil {
		resp.Diagnostics.AddError("Failed to create backup schedule", err.Error())
		return
	}

	// Persist state immediately: the schedule now exists, and Terraform must
	// track it even if the follow-up deactivation below fails.
	resp.Diagnostics.Append(flattenSchedule(ctx, created, &plan)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Schedules are always created ACTIVE; deactivate if the plan says so.
	if wantDisabled {
		toggled, err := r.client.BackupSchedule.ToggleBackupSchedule(ctx, &pb.ToggleBackupScheduleRequest{
			Id:          created.GetId(),
			ActiveState: false,
		})
		if err != nil {
			resp.Diagnostics.AddError(
				"Failed to deactivate backup schedule after creation",
				fmt.Sprintf("backup schedule %s was created but could not be deactivated: %s", created.GetId(), err.Error()),
			)
			return
		}
		resp.Diagnostics.Append(flattenSchedule(ctx, toggled, &plan)...)
		if resp.Diagnostics.HasError() {
			return
		}
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
	}
}

func (r *backupScheduleResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state backupScheduleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	schedule, err := r.client.BackupSchedule.GetBackupSchedule(ctx, &pb.GetBackupScheduleRequest{Id: state.ID.ValueString()})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			resp.State.RemoveResource(ctx)
			return
		}
		resp.Diagnostics.AddError("Failed to read backup schedule", err.Error())
		return
	}
	// Deletion is soft on the YDBCP side; a DELETED schedule is gone from Terraform's perspective.
	if schedule.GetStatus() == pb.BackupSchedule_DELETED {
		resp.State.RemoveResource(ctx)
		return
	}

	resp.Diagnostics.Append(flattenSchedule(ctx, schedule, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *backupScheduleResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state backupScheduleModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Server-computed values may be unknown in the plan; the API rejects
	// updates without them, so send the current values back.
	if plan.RecoveryPointObjective.IsUnknown() {
		plan.RecoveryPointObjective = state.RecoveryPointObjective
	}
	if plan.TTL.IsUnknown() {
		plan.TTL = state.TTL
	}

	var schedule *pb.BackupSchedule
	if updateNeeded(plan, state) {
		settings, diags := expandScheduleSettings(ctx, plan)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}

		// The API has no field mask: always send the full desired state.
		updated, err := r.client.BackupSchedule.UpdateBackupSchedule(ctx, &pb.UpdateBackupScheduleRequest{
			Id:                   state.ID.ValueString(),
			SourcePaths:          expandStringList(ctx, plan.SourcePaths, &resp.Diagnostics),
			SourcePathsToExclude: expandStringList(ctx, plan.SourcePathsToExclude, &resp.Diagnostics),
			ScheduleName:         plan.Name.ValueString(),
			ScheduleSettings:     settings,
		})
		if err != nil {
			resp.Diagnostics.AddError("Failed to update backup schedule", err.Error())
			return
		}
		schedule = updated
	}

	if !plan.Enabled.Equal(state.Enabled) {
		toggled, err := r.client.BackupSchedule.ToggleBackupSchedule(ctx, &pb.ToggleBackupScheduleRequest{
			Id:          state.ID.ValueString(),
			ActiveState: plan.Enabled.ValueBool(),
		})
		if err != nil {
			resp.Diagnostics.AddError("Failed to toggle backup schedule", err.Error())
			return
		}
		schedule = toggled
	}

	if schedule == nil {
		// nothing changed server-side; keep the planned state
		resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
		return
	}

	resp.Diagnostics.Append(flattenSchedule(ctx, schedule, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// updateNeeded reports whether any attribute handled by UpdateBackupSchedule
// differs between plan and state, allowing a pure enabled flip to skip the
// Update RPC (which would otherwise recompute next_launch and re-validate
// source paths server-side).
func updateNeeded(plan, state backupScheduleModel) bool {
	return !plan.Name.Equal(state.Name) ||
		!plan.SourcePaths.Equal(state.SourcePaths) ||
		!plan.SourcePathsToExclude.Equal(state.SourcePathsToExclude) ||
		!plan.Crontab.Equal(state.Crontab) ||
		!plan.TTL.Equal(state.TTL) ||
		!plan.RecoveryPointObjective.Equal(state.RecoveryPointObjective)
}

func (r *backupScheduleResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state backupScheduleModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}

	_, err := r.client.BackupSchedule.DeleteBackupSchedule(ctx, &pb.DeleteBackupScheduleRequest{Id: state.ID.ValueString()})
	if err != nil {
		code := status.Code(err)
		// NotFound: the row is gone; FailedPrecondition "already deleted":
		// the soft delete already happened out of band. Both mean done.
		if code == codes.NotFound ||
			(code == codes.FailedPrecondition && strings.Contains(err.Error(), "already deleted")) {
			return
		}
		resp.Diagnostics.AddError("Failed to delete backup schedule", err.Error())
	}
}

func (r *backupScheduleResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	resource.ImportStatePassthroughID(ctx, path.Root("id"), req, resp)
}

// positiveDurationValidator rejects zero and negative durations; the server
// stores a zero TTL as "expire immediately" and rejects a zero RPO.
type positiveDurationValidator struct{}

func (positiveDurationValidator) Description(context.Context) string {
	return "duration must be greater than zero"
}

func (v positiveDurationValidator) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (positiveDurationValidator) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}
	d, err := time.ParseDuration(req.ConfigValue.ValueString())
	if err != nil {
		return // the GoDuration type reports format errors itself
	}
	if d <= 0 {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid duration", "duration must be greater than zero")
	}
}

func expandScheduleSettings(_ context.Context, plan backupScheduleModel) (*pb.BackupScheduleSettings, diag.Diagnostics) {
	var diags diag.Diagnostics
	settings := &pb.BackupScheduleSettings{
		SchedulePattern: &pb.BackupSchedulePattern{Crontab: plan.Crontab.ValueString()},
	}
	if !plan.TTL.IsNull() && !plan.TTL.IsUnknown() {
		d, dg := plan.TTL.ValueGoDuration()
		diags.Append(dg...)
		settings.Ttl = durationpb.New(d)
	}
	if !plan.RecoveryPointObjective.IsNull() && !plan.RecoveryPointObjective.IsUnknown() {
		d, dg := plan.RecoveryPointObjective.ValueGoDuration()
		diags.Append(dg...)
		settings.RecoveryPointObjective = durationpb.New(d)
	}
	return settings, diags
}

func expandStringList(ctx context.Context, l types.List, diags *diag.Diagnostics) []string {
	if l.IsNull() || l.IsUnknown() {
		return nil
	}
	var out []string
	diags.Append(l.ElementsAs(ctx, &out, false)...)
	return out
}

// flattenSchedule maps an API response onto the model, preserving
// null-vs-empty distinctions the config may rely on.
func flattenSchedule(ctx context.Context, s *pb.BackupSchedule, m *backupScheduleModel) diag.Diagnostics {
	var diags diag.Diagnostics

	m.ID = types.StringValue(s.GetId())
	m.ContainerID = types.StringValue(s.GetContainerId())
	m.DatabaseName = types.StringValue(s.GetDatabaseName())
	m.DatabaseEndpoint = types.StringValue(s.GetEndpoint())
	m.Status = types.StringValue(s.GetStatus().String())
	m.Enabled = types.BoolValue(s.GetStatus() == pb.BackupSchedule_ACTIVE)

	if s.GetScheduleName() != "" || !m.Name.IsNull() {
		m.Name = types.StringValue(s.GetScheduleName())
	}
	if s.GetRootPath() != "" || !m.RootPath.IsNull() {
		m.RootPath = types.StringValue(s.GetRootPath())
	}

	m.SourcePaths = flattenStringList(ctx, s.GetSourcePaths(), m.SourcePaths, &diags)
	m.SourcePathsToExclude = flattenStringList(ctx, s.GetSourcePathsToExclude(), m.SourcePathsToExclude, &diags)

	settings := s.GetScheduleSettings()
	if settings == nil {
		diags.AddError("Invalid API response", "backup schedule has no schedule_settings")
		return diags
	}
	m.Crontab = types.StringValue(settings.GetSchedulePattern().GetCrontab())
	m.TTL = flattenDuration(ctx, settings.GetTtl(), m.TTL)
	m.RecoveryPointObjective = flattenDuration(ctx, settings.GetRecoveryPointObjective(), m.RecoveryPointObjective)
	return diags
}

// flattenDuration keeps the prior spelling (e.g. "24h") when it is
// semantically equal to the server's canonical form ("24h0m0s").
func flattenDuration(ctx context.Context, d *durationpb.Duration, prior timetypes.GoDuration) timetypes.GoDuration {
	if d == nil {
		return timetypes.NewGoDurationNull()
	}
	value := timetypes.NewGoDurationValue(d.AsDuration())
	if !prior.IsNull() && !prior.IsUnknown() {
		if eq, dg := prior.StringSemanticEquals(ctx, value); eq && !dg.HasError() {
			return prior
		}
	}
	return value
}

// flattenStringList keeps a null state value when the server reports an empty
// list, so that "attribute omitted" round-trips as null instead of [].
func flattenStringList(ctx context.Context, values []string, prior types.List, diags *diag.Diagnostics) types.List {
	if len(values) == 0 && (prior.IsNull() || prior.IsUnknown()) {
		return types.ListNull(types.StringType)
	}
	l, dg := types.ListValueFrom(ctx, types.StringType, values)
	diags.Append(dg...)
	return l
}
