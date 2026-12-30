package storage

import (
	"bytes"
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

type recordingObjectStore struct {
	put    *s3.PutObjectInput
	delete *s3.DeleteObjectInput
}

func (s *recordingObjectStore) PutObject(_ context.Context, input *s3.PutObjectInput, _ ...func(*s3.Options)) (*s3.PutObjectOutput, error) {
	s.put = input
	return &s3.PutObjectOutput{}, nil
}

func (s *recordingObjectStore) DeleteObject(_ context.Context, input *s3.DeleteObjectInput, _ ...func(*s3.Options)) (*s3.DeleteObjectOutput, error) {
	s.delete = input
	return &s3.DeleteObjectOutput{}, nil
}

func TestObjectStoreHelpersBuildRequests(t *testing.T) {
	store := &recordingObjectStore{}
	if err := PutPublicObject(store, "bucket", "key", "video/mp4", bytes.NewReader([]byte("body"))); err != nil {
		t.Fatalf("put object: %v", err)
	}
	if aws.ToString(store.put.Bucket) != "bucket" || aws.ToString(store.put.Key) != "key" || string(store.put.ACL) != "" {
		t.Fatalf("unexpected put request: %#v", store.put)
	}
	if err := DeleteObject(store, "bucket", "key"); err != nil {
		t.Fatalf("delete object: %v", err)
	}
	if aws.ToString(store.delete.Bucket) != "bucket" || aws.ToString(store.delete.Key) != "key" {
		t.Fatalf("unexpected delete request: %#v", store.delete)
	}
}
