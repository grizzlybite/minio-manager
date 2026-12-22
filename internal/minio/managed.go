package minio

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	apperrors "github.com/grizzlybite/minio-manager/internal/errors"
	"github.com/grizzlybite/minio-manager/internal/state"
	miniogo "github.com/minio/minio-go/v7"
)

// Defaults for where the managed-resources state is kept on the cluster.
const (
	DefaultStateBucket = "minio-manager-state"
	DefaultStateName   = "default"
)

// stateFormatVersion is the schema version of the stored state document.
const stateFormatVersion = 1

// stateDocument is the JSON stored at the configured state object key.
type stateDocument struct {
	Version   int           `json:"version"`
	UpdatedAt time.Time     `json:"updated_at"`
	Managed   state.Managed `json:"managed"`
}

// LoadManaged reads the managed-resources state. A missing state bucket or
// object means nothing is managed yet. Any other failure is an error: treating
// it as empty would make the next save forget every managed resource.
func (c *Client) LoadManaged(ctx context.Context, bucket, key string) (state.Managed, error) {
	ctx, cancel := c.limits.read(ctx)
	defer cancel()

	fail := func(err error) (state.Managed, error) {
		return state.Managed{}, &apperrors.MinioError{Op: "read state", Kind: apperrors.ResourceBucket, Resource: bucket + "/" + key, Cause: err}
	}
	obj, err := c.S3.GetObject(ctx, bucket, key, miniogo.GetObjectOptions{})
	if err != nil {
		return fail(err)
	}
	defer obj.Close()

	data, err := io.ReadAll(obj)
	if err != nil {
		if code := miniogo.ToErrorResponse(err).Code; code == "NoSuchKey" || code == "NoSuchBucket" {
			return state.Managed{}, nil
		}
		return fail(err)
	}

	var doc stateDocument
	if err := json.Unmarshal(data, &doc); err != nil {
		return fail(fmt.Errorf("decode: %w", err))
	}
	if doc.Version != stateFormatVersion {
		return fail(fmt.Errorf("unsupported state version %d (want %d)", doc.Version, stateFormatVersion))
	}
	return doc.Managed, nil
}

// SaveManaged writes the managed-resources state, creating the state bucket
// (with versioning, so earlier states can be recovered) on first use.
func (c *Client) SaveManaged(ctx context.Context, bucket, key string, managed state.Managed) error {
	fail := func(op string, err error) error {
		return &apperrors.MinioError{Op: op, Kind: apperrors.ResourceBucket, Resource: bucket, Cause: err}
	}

	exists, err := c.S3.BucketExists(ctx, bucket)
	if err != nil {
		return fail("check state bucket", err)
	}
	if !exists {
		if err := c.S3.MakeBucket(ctx, bucket, miniogo.MakeBucketOptions{}); err != nil {
			return fail("create state bucket", err)
		}
		if err := c.applyVersioning(ctx, bucket, true); err != nil {
			return err
		}
		c.log.Info("state bucket created", "bucket", bucket)
	}

	data, err := json.MarshalIndent(stateDocument{
		Version:   stateFormatVersion,
		UpdatedAt: time.Now().UTC(),
		Managed:   managed,
	}, "", "  ")
	if err != nil {
		return fail("encode state", err)
	}
	_, err = c.S3.PutObject(ctx, bucket, key, bytes.NewReader(data), int64(len(data)),
		miniogo.PutObjectOptions{ContentType: "application/json"})
	if err != nil {
		return fail("write state", err)
	}
	return nil
}

// bucketEmpty reports whether a bucket holds no objects, including noncurrent
// versions and delete markers (which also block RemoveBucket).
func (c *Client) bucketEmpty(ctx context.Context, name string) (bool, error) {
	ctx, cancel := c.limits.read(ctx)
	defer cancel() // also stops the listing goroutine after the first object

	obj, ok := <-c.S3.ListObjects(ctx, name, miniogo.ListObjectsOptions{
		Recursive: true, WithVersions: true, MaxKeys: 1,
	})
	switch {
	case !ok: // channel closed without a single entry
		return true, nil
	case obj.Err != nil:
		return false, &apperrors.MinioError{Op: "list objects", Kind: apperrors.ResourceBucket, Resource: name, Cause: obj.Err}
	default:
		return false, nil
	}
}
