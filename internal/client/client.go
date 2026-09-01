package client

import (
	"context"
	"crypto/tls"
	"fmt"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"

	pb "github.com/ydb-platform/ydbcp/pkg/proto/ydbcp/v1alpha1"
)

type Config struct {
	Endpoint string
	Token    string
	Insecure bool
}

// Client is a thin wrapper over the ydbcp gRPC services.
type Client struct {
	conn *grpc.ClientConn

	BackupSchedule pb.BackupScheduleServiceClient
	Backup         pb.BackupServiceClient
	Operation      pb.OperationServiceClient
}

// bearerCreds injects "authorization: Bearer <token>" metadata into every RPC.
// The token source is resolved once at provider configure time; ydbcp's auth
// plugin on the server side decides what the token means.
type bearerCreds struct {
	token  string
	secure bool
}

func (c bearerCreds) GetRequestMetadata(_ context.Context, _ ...string) (map[string]string, error) {
	return map[string]string{"authorization": "Bearer " + c.token}, nil
}

func (c bearerCreds) RequireTransportSecurity() bool { return c.secure }

func New(_ context.Context, cfg Config) (*Client, error) {
	var opts []grpc.DialOption
	if cfg.Insecure {
		opts = append(opts, grpc.WithTransportCredentials(insecure.NewCredentials()))
	} else {
		opts = append(opts, grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS12})))
	}
	if cfg.Token != "" {
		opts = append(opts, grpc.WithPerRPCCredentials(bearerCreds{token: cfg.Token, secure: !cfg.Insecure}))
	}
	conn, err := grpc.NewClient(cfg.Endpoint, opts...)
	if err != nil {
		return nil, fmt.Errorf("create ydbcp client for %s: %w", cfg.Endpoint, err)
	}
	return &Client{
		conn:           conn,
		BackupSchedule: pb.NewBackupScheduleServiceClient(conn),
		Backup:         pb.NewBackupServiceClient(conn),
		Operation:      pb.NewOperationServiceClient(conn),
	}, nil
}

func (c *Client) Close() error {
	return c.conn.Close()
}
