package provider

import (
	"context"
	"fmt"
	"os"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/ydb-platform/terraform-provider-ydbcp/internal/client"
)

var _ provider.Provider = (*ydbcpProvider)(nil)

type ydbcpProvider struct {
	version string
}

func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &ydbcpProvider{version: version}
	}
}

type providerModel struct {
	Endpoint types.String `tfsdk:"endpoint"`
	Token    types.String `tfsdk:"token"`
	Insecure types.Bool   `tfsdk:"insecure"`
}

func (p *ydbcpProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "ydbcp"
	resp.Version = p.version
}

func (p *ydbcpProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Interact with a [YDBCP](https://github.com/ydb-platform/ydbcp) (YDB Control Plane) " +
			"backup service: manage backup schedules.",
		Attributes: map[string]schema.Attribute{
			"endpoint": schema.StringAttribute{
				MarkdownDescription: "YDBCP gRPC endpoint as `host:port`. May also be set via the `YDBCP_ENDPOINT` environment variable.",
				Optional:            true,
			},
			"token": schema.StringAttribute{
				MarkdownDescription: "Bearer token sent as gRPC `authorization` metadata (on Nebius, an IAM token). " +
					"May also be set via the `NEBIUS_IAM_TOKEN` or `YDBCP_TOKEN` environment variables. " +
					"May be omitted for YDBCP deployments that run without authentication.",
				Optional:  true,
				Sensitive: true,
			},
			"insecure": schema.BoolAttribute{
				MarkdownDescription: "Connect without TLS. Intended for local development only.",
				Optional:            true,
			},
		},
	}
}

func (p *ydbcpProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var cfg providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}

	// values derived from other resources may be unknown at plan time; the
	// client cannot be configured with them
	for attr, v := range map[string]interface{ IsUnknown() bool }{
		"endpoint": cfg.Endpoint,
		"token":    cfg.Token,
		"insecure": cfg.Insecure,
	} {
		if v.IsUnknown() {
			resp.Diagnostics.AddAttributeError(
				path.Root(attr),
				"Unknown provider configuration value",
				fmt.Sprintf("The %q attribute is not known until apply; set it from a static value or environment variable.", attr),
			)
		}
	}
	if resp.Diagnostics.HasError() {
		return
	}

	endpoint := cfg.Endpoint.ValueString()
	if endpoint == "" {
		endpoint = os.Getenv("YDBCP_ENDPOINT")
	}
	if endpoint == "" {
		resp.Diagnostics.AddAttributeError(
			path.Root("endpoint"),
			"Missing YDBCP endpoint",
			"Set the \"endpoint\" provider attribute or the YDBCP_ENDPOINT environment variable.",
		)
		return
	}

	token := cfg.Token.ValueString()
	if token == "" {
		token = os.Getenv("NEBIUS_IAM_TOKEN")
	}
	if token == "" {
		token = os.Getenv("YDBCP_TOKEN")
	}

	c, err := client.New(ctx, client.Config{
		Endpoint: endpoint,
		Token:    token,
		Insecure: cfg.Insecure.ValueBool(),
	})
	if err != nil {
		resp.Diagnostics.AddError("Unable to create YDBCP client", err.Error())
		return
	}
	resp.ResourceData = c
	resp.DataSourceData = c
}

func (p *ydbcpProvider) Resources(_ context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		NewBackupScheduleResource,
	}
}

func (p *ydbcpProvider) DataSources(_ context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{}
}
