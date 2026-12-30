package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"gorm.io/gorm"

	"atoman/internal/model"
)

var multiUnderscorePattern = regexp.MustCompile(`_+`)

// SanitizeName sanitizes artist and album names for consistent file paths
// Rules:
// 1. Convert to lowercase
// 2. Replace spaces and special chars with underscores
// 3. Remove consecutive underscores
// 4. Strip leading/trailing underscores
func SanitizeName(name string) string {
	if name == "" {
		return "unknown"
	}

	// Convert to lowercase
	result := strings.ToLower(name)

	// Replace any non-alphanumeric character (except Chinese/Japanese/Korean characters) with underscore
	var sb strings.Builder
	for _, r := range result {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || unicode.Is(unicode.Hangul, r) || unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) {
			sb.WriteRune(r)
		} else {
			sb.WriteRune('_')
		}
	}
	result = sb.String()

	// Replace consecutive underscores with single underscore
	result = multiUnderscorePattern.ReplaceAllString(result, "_")

	// Strip leading/trailing underscores
	result = strings.Trim(result, "_")

	if result == "" {
		return "unknown"
	}

	return result
}

// SafeUploadFilename returns a single safe path segment for uploaded files.
func SafeUploadFilename(filename string) (string, error) {
	name := strings.TrimSpace(filename)
	if name == "" || name == "." || name == ".." {
		return "", fmt.Errorf("invalid upload filename")
	}
	if strings.ContainsAny(name, `/\`) {
		return "", fmt.Errorf("upload filename must not contain path separators")
	}

	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	safeBase := SanitizeName(base)
	if ext == "" {
		return safeBase, nil
	}

	safeExt := SanitizeName(strings.TrimPrefix(ext, "."))
	return safeBase + "." + safeExt, nil
}

// InitS3Client initializes and returns an S3 client configured for Oracle Object Storage / R2 / MinIO
func InitS3Client() (*s3.Client, error) {
	var baseEndpoint *string
	if endpoint := strings.TrimSpace(os.Getenv("S3_ENDPOINT")); endpoint != "" {
		baseEndpoint = aws.String(endpoint)
	}
	region := strings.TrimSpace(os.Getenv("S3_REGION"))
	if region == "" {
		region = "auto"
	}
	s3Client := s3.New(s3.Options{
		Region:                     region,
		BaseEndpoint:               baseEndpoint,
		Credentials:                credentials.NewStaticCredentialsProvider(os.Getenv("AWS_ACCESS_KEY_ID"), os.Getenv("AWS_SECRET_ACCESS_KEY"), ""),
		UsePathStyle:               true, // Required for Oracle Object Storage / MinIO / R2 compatibility
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
	})
	return s3Client, nil
}

// ValidateS3Connection tests the S3 connection and permissions
func ValidateS3Connection(s3Client *s3.Client) error {
	bucket := os.Getenv("S3_BUCKET")

	// Test bucket access; bucket provisioning belongs to infrastructure/setup, not runtime startup.
	_, err := s3Client.HeadBucket(context.Background(), &s3.HeadBucketInput{
		Bucket: aws.String(bucket),
	})
	if err != nil {
		return fmt.Errorf("validate S3 bucket %q: %w", bucket, err)
	}

	log.Printf("S3 connection validated successfully for bucket: %s", bucket)
	return nil
}

// isLocalUploadURL reports whether a stored URL points to the local uploads tree.
func isLocalUploadURL(rawURL string) bool {
	return strings.HasPrefix(strings.TrimSpace(rawURL), "/uploads/")
}

// s3ObjectKeyFromURL extracts an object key from a configured S3/R2 URL.
// It returns false for local upload URLs or URLs that do not match S3_URL_PREFIX.
func s3ObjectKeyFromURL(rawURL string) (string, bool) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" || isLocalUploadURL(trimmed) {
		return "", false
	}

	prefix := strings.TrimRight(os.Getenv("S3_URL_PREFIX"), "/")
	if prefix == "" {
		return "", false
	}
	if !strings.HasPrefix(trimmed, prefix+"/") {
		return "", false
	}

	key := strings.TrimPrefix(trimmed, prefix+"/")
	if key == "" {
		return "", false
	}
	return key, true
}

// DeleteS3Object deletes an object from the configured S3 bucket
func DeleteS3Object(s3Client *s3.Client, key string) error {
	if key == "" {
		return nil
	}
	if s3Client == nil {
		log.Printf("Skipping S3 object deletion for %s: S3 client unavailable", key)
		return nil
	}

	bucket := os.Getenv("S3_BUCKET")
	if bucket == "" {
		log.Printf("Skipping S3 object deletion for %s: S3 bucket not configured", key)
		return nil
	}

	err := DeleteObject(s3Client, bucket, key)
	if err != nil {
		log.Printf("Failed to delete S3 object %s from bucket %s: %v", key, bucket, err)
		return err
	}
	log.Printf("Successfully deleted S3 object: %s from bucket: %s", key, bucket)
	return nil
}

// DeleteAlbumAndS3Objects deletes an album record and its associated S3 cover image
func DeleteAlbumAndS3Objects(db *gorm.DB, s3Client *s3.Client, album *model.Album) error {
	if coverKey, ok := s3ObjectKeyFromURL(album.CoverURL); ok {
		if err := DeleteS3Object(s3Client, coverKey); err != nil {
			log.Printf("Failed to delete cover file %s from S3: %v", coverKey, err)
			// Don't return error here, try to delete from DB anyway
		}
	}

	if err := db.Delete(&album).Error; err != nil {
		log.Printf("Failed to delete album %d from DB: %v", album.ID, err)
		return err
	}

	return nil
}

// SaveFileLocally saves an uploaded file to local uploads directory
// Returns the local file path and URL for database storage
func SaveFileLocally(file interface{}, filename, artist, album string) (string, string, error) {
	// Import required for file operations
	var reader interface {
		Read([]byte) (int, error)
	}

	// Type assertion for file reader
	if f, ok := file.(interface{ Read([]byte) (int, error) }); ok {
		reader = f
	} else {
		return "", "", os.ErrInvalid
	}

	// Create sanitized directory names for consistency
	safeArtist := SanitizeName(artist)
	safeAlbum := SanitizeName(album)
	safeFilename, err := SafeUploadFilename(filename)
	if err != nil {
		return "", "", err
	}

	// Create directory structure: uploads/music/artist/album/
	dir := filepath.Join("uploads", "music", safeArtist, safeAlbum)
	if err := os.MkdirAll(dir, 0755); err != nil {
		return "", "", err
	}

	// Create local file path
	localPath := filepath.Join(dir, safeFilename)
	dirAbs, err := filepath.Abs(dir)
	if err != nil {
		return "", "", err
	}
	localAbs, err := filepath.Abs(localPath)
	if err != nil {
		return "", "", err
	}
	rel, err := filepath.Rel(dirAbs, localAbs)
	if err != nil || rel == "." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
		return "", "", fmt.Errorf("upload path escapes target directory")
	}

	// Create file
	dst, err := os.Create(localPath)
	if err != nil {
		return "", "", err
	}
	defer dst.Close()

	// Copy uploaded file to local file
	buffer := make([]byte, 32*1024)
	for {
		n, err := reader.Read(buffer)
		if n > 0 {
			if _, writeErr := dst.Write(buffer[:n]); writeErr != nil {
				return "", "", writeErr
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return "", "", err
		}
	}

	// Generate local URL (relative path for serving)
	localURL := "/uploads/music/" + safeArtist + "/" + safeAlbum + "/" + safeFilename

	log.Printf("File saved locally: %s", localPath)
	return localPath, localURL, nil
}

// UploadLocalFileToS3 uploads a local file to S3 and returns the S3 URL
func UploadLocalFileToS3(s3Client *s3.Client, localPath string) (string, error) {
	if s3Client == nil {
		return "", fmt.Errorf("s3 client is nil")
	}

	bucket := os.Getenv("S3_BUCKET")
	if bucket == "" {
		return "", fmt.Errorf("S3_BUCKET is not configured")
	}

	s3URLPrefix := os.Getenv("S3_URL_PREFIX")
	if s3URLPrefix == "" {
		return "", fmt.Errorf("S3_URL_PREFIX is not configured")
	}

	// Open local file
	file, err := os.Open(localPath)
	if err != nil {
		return "", err
	}
	defer file.Close()

	// Extract S3 key from local path
	// uploads/music/Artist/Album/file.mp3 -> music/Artist/Album/file.mp3
	s3Key := strings.TrimPrefix(localPath, "uploads/")
	s3Key = strings.ReplaceAll(s3Key, "\\", "/") // Windows compatibility

	// Upload to S3
	_, err = s3Client.PutObject(context.Background(), &s3.PutObjectInput{
		Bucket: aws.String(bucket),
		Key:    aws.String(s3Key),
		Body:   file,
	})
	if err != nil {
		return "", err
	}

	// Generate S3 URL
	s3URL := s3URLPrefix + "/" + s3Key
	log.Printf("File uploaded to S3: %s -> %s", localPath, s3URL)

	return s3URL, nil
}

// DeleteLocalFile deletes a file from local uploads directory
func DeleteLocalFile(localPath string) error {
	if localPath == "" {
		return nil
	}

	// Only delete files in uploads directory for safety
	if !strings.HasPrefix(localPath, "uploads/") {
		log.Printf("Skipping deletion of non-upload file: %s", localPath)
		return nil
	}

	if err := os.Remove(localPath); err != nil {
		log.Printf("Failed to delete local file %s: %v", localPath, err)
		return err
	}

	log.Printf("Successfully deleted local file: %s", localPath)
	return nil
}

// GetLocalPathFromURL extracts local file path from URL
// /uploads/music/Artist/Album/file.mp3 -> uploads/music/Artist/Album/file.mp3
func GetLocalPathFromURL(url string) string {
	if strings.HasPrefix(url, "/uploads/") {
		return strings.TrimPrefix(url, "/")
	}
	return ""
}

// SaveFileToPath writes an io.Reader to the specified destination path.
// The caller is responsible for creating parent directories beforehand.
func SaveFileToPath(reader interface{ Read([]byte) (int, error) }, destPath string) error {
	dst, err := os.Create(destPath)
	if err != nil {
		return err
	}
	defer dst.Close()

	buf := make([]byte, 32*1024)
	for {
		n, readErr := reader.Read(buf)
		if n > 0 {
			if _, writeErr := dst.Write(buf[:n]); writeErr != nil {
				return writeErr
			}
		}
		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return readErr
		}
	}
	return nil
}

// DeleteSongAndS3Objects deletes a song record and its associated files
func DeleteSongAndS3Objects(db *gorm.DB, s3Client *s3.Client, song *model.Song) error {
	if song.AudioURL != "" {
		if song.AudioSource == "local" {
			localPath := GetLocalPathFromURL(song.AudioURL)
			if localPath != "" {
				DeleteLocalFile(localPath)
			}
		} else if song.AudioSource == "s3" {
			if audioKey, ok := s3ObjectKeyFromURL(song.AudioURL); ok {
				if err := DeleteS3Object(s3Client, audioKey); err != nil {
					log.Printf("Failed to delete audio file %s from S3: %v", audioKey, err)
				}
			}
		}
	}

	if song.CoverURL != "" && (song.Album == nil || song.CoverURL != song.Album.CoverURL) {
		if song.CoverSource == "local" || isLocalUploadURL(song.CoverURL) {
			localPath := GetLocalPathFromURL(song.CoverURL)
			if localPath != "" {
				DeleteLocalFile(localPath)
			}
		} else if song.CoverSource == "s3" {
			if coverKey, ok := s3ObjectKeyFromURL(song.CoverURL); ok {
				if err := DeleteS3Object(s3Client, coverKey); err != nil {
					log.Printf("Failed to delete cover file %s from S3: %v", coverKey, err)
				}
			}
		}
	}

	if err := db.Delete(&song).Error; err != nil {
		log.Printf("Failed to delete song %d from DB: %v", song.ID, err)
		return err
	}

	return nil
}
