package storage

import (
	"context"
	"io"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

// ObjectWriter is the smallest shared contract needed by ordinary uploads.
type ObjectWriter interface {
	PutObject(context.Context, *s3.PutObjectInput, ...func(*s3.Options)) (*s3.PutObjectOutput, error)
}

// ObjectDeleter is the smallest shared contract needed by object cleanup.
type ObjectDeleter interface {
	DeleteObject(context.Context, *s3.DeleteObjectInput, ...func(*s3.Options)) (*s3.DeleteObjectOutput, error)
}

// ImmutableCacheControl is applied to content-addressed or UUID-keyed public assets.
const ImmutableCacheControl = "public, max-age=31536000, immutable"

func PutPublicObject(store ObjectWriter, bucket, key, contentType string, body io.ReadSeeker) error {
	return putPublicObject(store, bucket, key, contentType, "", body)
}

// PutImmutablePublicObject uploads a public object with long-lived immutable HTTP caching.
func PutImmutablePublicObject(store ObjectWriter, bucket, key, contentType string, body io.ReadSeeker) error {
	return putPublicObject(store, bucket, key, contentType, ImmutableCacheControl, body)
}

func putPublicObject(store ObjectWriter, bucket, key, contentType, cacheControl string, body io.ReadSeeker) error {
	input := &s3.PutObjectInput{
		Bucket:      aws.String(bucket),
		Key:         aws.String(key),
		Body:        body,
		ContentType: aws.String(contentType),
	}
	if cacheControl != "" {
		input.CacheControl = aws.String(cacheControl)
	}
	_, err := store.PutObject(context.Background(), input)
	return err
}

func DeleteObject(store ObjectDeleter, bucket, key string) error {
	_, err := store.DeleteObject(context.Background(), &s3.DeleteObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(key),
	})
	return err
}
