package music

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"atoman/internal/platform/apperr"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/feature/s3/transfermanager"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
)

type albumImportMultipartStore interface {
	PutObject(key string, contentType string, body io.Reader) error
	CreateMultipartUpload(key string, contentType string) (string, error)
	PresignUploadPart(key string, uploadID string, partNumber int, expires time.Duration) (string, error)
	CompleteMultipartUpload(key string, uploadID string, parts []AlbumImportMultipartPartDTO) error
	ObjectSize(key string) (int64, error)
	AbortMultipartUpload(key string, uploadID string) error
	OpenObject(key string) (io.ReadCloser, error)
	DeleteObject(key string) error
}

type s3AlbumImportMultipartStore struct {
	client *s3.Client
	bucket string
}

const immutableMusicPlaybackCacheControl = "public, max-age=31536000, immutable"

func musicPlaybackCacheControl(contentType string) string {
	if strings.EqualFold(strings.TrimSpace(contentType), "audio/mpeg") {
		return immutableMusicPlaybackCacheControl
	}
	return ""
}

type s3MediaImportStore struct{ source, playback albumImportMultipartStore }

func NewMusicImportMediaStore(client *s3.Client) mediaImportStore {
	source := newS3AlbumImportMultipartStore(client)
	bucket := strings.TrimSpace(os.Getenv("MUSIC_PLAYBACK_BUCKET"))
	if bucket == "" {
		bucket = strings.TrimSpace(os.Getenv("S3_BUCKET"))
	}
	if source == nil || bucket == "" {
		return nil
	}
	return &s3MediaImportStore{source: source, playback: &s3AlbumImportMultipartStore{client: client, bucket: bucket}}
}

func (s *s3MediaImportStore) OpenObject(key string) (io.ReadCloser, error) {
	return s.source.OpenObject(key)
}
func (s *s3MediaImportStore) PutObject(key, contentType string, body io.Reader) error {
	return s.playback.PutObject(key, contentType, body)
}

func newS3AlbumImportMultipartStore(client *s3.Client) albumImportMultipartStore {
	bucket := strings.TrimSpace(os.Getenv("MUSIC_SOURCE_BUCKET"))
	if bucket == "" {
		bucket = strings.TrimSpace(os.Getenv("S3_BUCKET"))
	}
	if client == nil || bucket == "" {
		return nil
	}
	return &s3AlbumImportMultipartStore{client: client, bucket: bucket}
}

func newS3PublicMusicMultipartStore(client *s3.Client) albumImportMultipartStore {
	bucket := strings.TrimSpace(os.Getenv("S3_BUCKET"))
	if client == nil || bucket == "" {
		return nil
	}
	return &s3AlbumImportMultipartStore{client: client, bucket: bucket}
}

// NewMusicImportObjectStore creates the source-object cleanup store used by
// the independent import worker.
func NewMusicImportObjectStore(client *s3.Client) MusicImportObjectStore {
	return newS3AlbumImportMultipartStore(client)
}

func (s *s3AlbumImportMultipartStore) CreateMultipartUpload(key string, contentType string) (string, error) {
	out, err := s.client.CreateMultipartUpload(context.Background(), &s3.CreateMultipartUploadInput{
		Bucket:      aws.String(s.bucket),
		Key:         aws.String(key),
		ContentType: aws.String(contentType),
	})
	if err != nil {
		return "", err
	}
	return aws.ToString(out.UploadId), nil
}

func (s *s3AlbumImportMultipartStore) PutObject(key string, contentType string, body io.Reader) error {
	input := &transfermanager.UploadObjectInput{
		Bucket:      aws.String(s.bucket),
		Key:         aws.String(key),
		ContentType: aws.String(contentType),
		Body:        body,
	}
	if cacheControl := musicPlaybackCacheControl(contentType); cacheControl != "" {
		input.CacheControl = aws.String(cacheControl)
	}
	_, err := transfermanager.New(s.client).UploadObject(context.Background(), input)
	return err
}

func (s *s3AlbumImportMultipartStore) PresignUploadPart(key string, uploadID string, partNumber int, expires time.Duration) (string, error) {
	presigned, err := s3.NewPresignClient(s.client).PresignUploadPart(context.Background(), &s3.UploadPartInput{
		Bucket:     aws.String(s.bucket),
		Key:        aws.String(key),
		UploadId:   aws.String(uploadID),
		PartNumber: aws.Int32(int32(partNumber)),
	}, s3.WithPresignExpires(expires))
	if err != nil {
		return "", err
	}
	signedURL := presigned.URL
	if _, err := url.ParseRequestURI(signedURL); err != nil {
		return "", err
	}
	return signedURL, nil
}

func (s *s3AlbumImportMultipartStore) CompleteMultipartUpload(key string, uploadID string, parts []AlbumImportMultipartPartDTO) error {
	completedParts := make([]types.CompletedPart, 0, len(parts))
	for _, part := range parts {
		completedParts = append(completedParts, types.CompletedPart{
			ETag:       aws.String(part.ETag),
			PartNumber: aws.Int32(int32(part.PartNumber)),
		})
	}
	_, err := s.client.CompleteMultipartUpload(context.Background(), &s3.CompleteMultipartUploadInput{
		Bucket:   aws.String(s.bucket),
		Key:      aws.String(key),
		UploadId: aws.String(uploadID),
		MultipartUpload: &types.CompletedMultipartUpload{
			Parts: completedParts,
		},
	})
	return err
}

func (s *s3AlbumImportMultipartStore) ObjectSize(key string) (int64, error) {
	out, err := s.client.HeadObject(context.Background(), &s3.HeadObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return 0, err
	}
	return aws.ToInt64(out.ContentLength), nil
}

func (s *s3AlbumImportMultipartStore) AbortMultipartUpload(key string, uploadID string) error {
	_, err := s.client.AbortMultipartUpload(context.Background(), &s3.AbortMultipartUploadInput{
		Bucket:   aws.String(s.bucket),
		Key:      aws.String(key),
		UploadId: aws.String(uploadID),
	})
	return err
}

func (s *s3AlbumImportMultipartStore) OpenObject(key string) (io.ReadCloser, error) {
	out, err := s.client.GetObject(context.Background(), &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		return nil, err
	}
	return out.Body, nil
}

func (s *s3AlbumImportMultipartStore) DeleteObject(key string) error {
	_, err := s.client.DeleteObject(context.Background(), &s3.DeleteObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	})
	return err
}

func requireAlbumImportMultipartStore(store albumImportMultipartStore) error {
	if store == nil {
		return apperr.New(http.StatusServiceUnavailable, "storage.unavailable", "Storage is unavailable", nil)
	}
	return nil
}
