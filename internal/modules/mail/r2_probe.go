package mail

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

// MailR2ObjectProbeAPI is purposefully limited to synthetic object operations.
type MailR2ObjectProbeAPI interface {
	PutObject(context.Context, *s3.PutObjectInput, ...func(*s3.Options)) (*s3.PutObjectOutput, error)
	GetObject(context.Context, *s3.GetObjectInput, ...func(*s3.Options)) (*s3.GetObjectOutput, error)
	DeleteObject(context.Context, *s3.DeleteObjectInput, ...func(*s3.Options)) (*s3.DeleteObjectOutput, error)
	HeadObject(context.Context, *s3.HeadObjectInput, ...func(*s3.Options)) (*s3.HeadObjectOutput, error)
}

// ProbePrivateMailObjects requires an explicit caller. No code invokes this
// automatically on production startup. It never accesses the public bucket.
func ProbePrivateMailObjects(client MailR2ObjectProbeAPI, cfg R2Config) error {
	if client == nil {
		return errors.New("Mail private R2 client unavailable")
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	for _, bucket := range []string{cfg.BlobBucket, cfg.PendingBucket} {
		if err := probeOneMailBucket(client, bucket); err != nil {
			return fmt.Errorf("Private mail bucket %s verification failed: %w", bucket, err)
		}
	}
	return nil
}

func probeOneMailBucket(api MailR2ObjectProbeAPI, bucket string) (outErr error) {
	ctx := context.Background()
	nonce := make([]byte, 16)
	if _, err := rand.Read(nonce); err != nil {
		return errors.New("Cannot create random mail storage test key")
	}
	key := "__atoman-mail-probe/" + hex.EncodeToString(nonce)
	payload := []byte("Atoman mail synthetic storage permission test " + hex.EncodeToString(nonce))
	digest := sha256.Sum256(payload)
	// Clean up on failure too. Never enumerate or overwrite other mail objects.
	defer func() {
		if outErr != nil {
			_, _ = api.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
		}
	}()
	if _, err := api.PutObject(ctx, &s3.PutObjectInput{Bucket: aws.String(bucket), Key: aws.String(key), Body: bytes.NewReader(payload), ContentType: aws.String("application/octet-stream")}); err != nil {
		return errors.New("Synthetic PutObject failed")
	}
	item, err := api.GetObject(ctx, &s3.GetObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)})
	if err != nil || item == nil || item.Body == nil {
		return errors.New("Synthetic GetObject failed")
	}
	data, readErr := io.ReadAll(io.LimitReader(item.Body, 1024))
	closeErr := item.Body.Close()
	if readErr != nil || closeErr != nil || sha256.Sum256(data) != digest {
		return errors.New("Synthetic GetObject integrity check failed")
	}
	if _, err := api.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)}); err != nil {
		return errors.New("Synthetic DeleteObject failed")
	}
	if _, err := api.HeadObject(ctx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String(key)}); err == nil {
		return errors.New("Synthetic test object still exists after deletion")
	} else {
		var respErr *smithyhttp.ResponseError
		if errors.As(err, &respErr) && respErr.HTTPStatusCode() == 404 {
			return nil
		}
		var apiErr smithy.APIError
		if errors.As(err, &apiErr) && (apiErr.ErrorCode() == "NotFound" || apiErr.ErrorCode() == "NoSuchKey") {
			return nil
		}
		return errors.New("Synthetic test object deletion cannot be confirmed")
	}
}
