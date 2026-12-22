// Package minio wraps the MinIO S3 client (minio-go/v7) and the MinIO admin
// client (madmin-go/v4), and implements reading current state and reconciling
// it towards the desired state.
package minio

import (
	"fmt"
	"log/slog"
	"time"

	madmin "github.com/minio/madmin-go/v4"
	miniogo "github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// Client bundles the S3 data-plane client and the admin control-plane client,
// both pointed at the same MinIO deployment.
type Client struct {
	S3    *miniogo.Client
	Admin *madmin.AdminClient

	limits limits
	log    *slog.Logger
}

// Config holds the connection parameters required to build a Client. Values are
// expected to be already resolved by the caller following the
// flags > YAML > ENV priority.
type Config struct {
	Endpoint  string
	AccessKey string
	SecretKey string
	TLS       bool

	// Concurrency caps the MinIO operations in flight at once (0 = default).
	Concurrency int
	// RequestTimeout bounds each read call and each mutating operation
	// (0 = default).
	RequestTimeout time.Duration
	// Logger receives operation logs (nil = slog.Default()).
	Logger *slog.Logger
}

// NewClient constructs both the S3 and admin clients from cfg. The endpoint
// must be a host[:port] without scheme; TLS toggles HTTPS.
func NewClient(cfg Config) (*Client, error) {
	if cfg.Endpoint == "" {
		return nil, fmt.Errorf("minio: endpoint is required")
	}

	creds := credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, "")

	s3, err := miniogo.New(cfg.Endpoint, &miniogo.Options{
		Creds:  creds,
		Secure: cfg.TLS,
	})
	if err != nil {
		return nil, fmt.Errorf("minio: new s3 client: %w", err)
	}

	admin, err := madmin.NewWithOptions(cfg.Endpoint, &madmin.Options{
		Creds:  creds,
		Secure: cfg.TLS,
	})
	if err != nil {
		return nil, fmt.Errorf("minio: new admin client: %w", err)
	}

	log := cfg.Logger
	if log == nil {
		log = slog.Default()
	}
	return &Client{
		S3:     s3,
		Admin:  admin,
		limits: newLimits(cfg.Concurrency, cfg.RequestTimeout),
		log:    log,
	}, nil
}
