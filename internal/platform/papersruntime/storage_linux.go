//go:build linux

package papersruntime

import (
	"context"
	"crypto/ed25519"
	"errors"
	"net/http"
	"time"

	"atoman/internal/platform/papersassets"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

func storageClient(c StorageCredential) (*papersassets.S3ConditionalAPI, error) {
	// The only destination is the audited local private MinIO listener.
	// Do not honor HTTP_PROXY, AWS credential chains or the web app's S3 URL.
	transport := &http.Transport{MaxIdleConns: 4, MaxIdleConnsPerHost: 4, ResponseHeaderTimeout: 30 * time.Second}
	client := s3.New(s3.Options{
		BaseEndpoint:               aws.String(StorageEndpoint),
		Region:                     "us-east-1",
		UsePathStyle:               true,
		Credentials:                credentials.NewStaticCredentialsProvider(c.AccessKey, c.SecretKey, ""),
		RetryMaxAttempts:           1,
		HTTPClient:                 &http.Client{Transport: transport, Timeout: 8 * time.Minute},
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
	})
	return papersassets.NewS3ConditionalAPI(client)
}

func verifyPrivateBucket(ctx context.Context, client *papersassets.S3ConditionalAPI, days int64) error {
	versioned, err := client.VersioningEnabled(ctx, PrivateBucket)
	if err != nil || !versioned {
		return errors.New("papers runtime: private versioning not verified")
	}
	locked, err := client.LockCompliant(ctx, PrivateBucket, days)
	if err != nil || !locked {
		return errors.New("papers runtime: private retention not verified")
	}
	return nil
}

func trustedRegistry(client papersassets.TrustedArchiveTransport, roots map[string]ed25519.PublicKey, days int64) (*papersassets.PrivateS3Registry, *papersassets.TrustedArchiveRegistry, error) {
	registry, err := papersassets.NewPrivateS3Registry(client, PrivateBucket, SharedBucket)
	if err != nil {
		return nil, nil, err
	}
	trusted, err := papersassets.NewTrustedArchiveRegistry(registry, roots, days)
	if err != nil {
		return nil, nil, err
	}
	return registry, trusted, nil
}

func verifyReleasePin(ctx context.Context, registry *papersassets.TrustedArchiveRegistry, trust TrustConfig) error {
	release, err := registry.LoadRelease(ctx, trust.EnvironmentDigest)
	if err != nil || release.Claim.PublisherKeyID != trust.SignerID ||
		release.Claim.Environment.RunscRelease != RunscRelease {
		return errors.New("papers runtime: approved signed release not available")
	}
	return nil
}
