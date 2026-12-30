package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"golang.org/x/sync/errgroup"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"atoman/internal/model"
	"atoman/internal/storage"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	smithyhttp "github.com/aws/smithy-go/transport/http"
	"github.com/google/uuid"
	"github.com/joho/godotenv"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const maxBytes = 5 * 1024 * 1024

type poster struct {
	QID         string `json:"qid"`
	File        string `json:"file"`
	SHA256      string `json:"sha256"`
	SourceID    string `json:"source_id"`
	SourceURL   string `json:"source_url"`
	License     string `json:"license"`
	PreviousURL string `json:"previous_url"`
	Bytes       int    `json:"bytes"`
}
type prepared struct {
	poster
	data   []byte
	mime   string
	workID uuid.UUID
	newURL string
	key    string
}

var qidPattern = regexp.MustCompile("^Q[1-9][0-9]{0,15}$")
var numberPattern = regexp.MustCompile("^[1-9][0-9]{0,17}$")

func validate(root string, p poster) (prepared, error) {
	result := prepared{poster: p}
	if !qidPattern.MatchString(p.QID) || !numberPattern.MatchString(p.SourceID) || p.SourceURL != "https://commons.wikimedia.org/?curid="+p.SourceID {
		return result, errors.New("invalid identity or provenance")
	}
	switch strings.ToLower(p.License) {
	case "public domain", "cc0", "cc0 1.0":
	default:
		return result, errors.New("license is not an approved public-domain source")
	}
	u, e := url.Parse(p.PreviousURL)
	if e != nil || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Host != "thumb.wikimedia.org" && u.Host != "upload.wikimedia.org") || !strings.HasPrefix(u.Path, "/wikipedia/commons/") {
		return result, errors.New("invalid previous image source")
	}
	if p.File != filepath.Base(p.File) || strings.ContainsAny(p.File, "/\\") || p.File == "." || p.File == ".." || len(p.SHA256) != 64 || p.Bytes <= 0 || p.Bytes > maxBytes {
		return result, errors.New("invalid file manifest")
	}
	name := filepath.Join(root, p.File)
	st, e := os.Lstat(name)
	if e != nil || !st.Mode().IsRegular() || st.Size() != int64(p.Bytes) {
		return result, errors.New("missing or invalid local file")
	}
	b, e := os.ReadFile(name)
	if e != nil {
		return result, e
	}
	h := sha256.Sum256(b)
	if hex.EncodeToString(h[:]) != p.SHA256 {
		return result, errors.New("checksum mismatch")
	}
	cfg, format, e := image.DecodeConfig(bytes.NewReader(b))
	if e != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 4096 || cfg.Height > 4096 || int64(cfg.Width)*int64(cfg.Height) > 12000000 {
		return result, errors.New("invalid image dimensions")
	}
	if _, decoded, e := image.Decode(bytes.NewReader(b)); e != nil || decoded != format {
		return result, errors.New("invalid image body")
	}
	ext := ""
	switch format {
	case "jpeg":
		result.mime = "image/jpeg"
		ext = ".jpg"
	case "png":
		result.mime = "image/png"
		ext = ".png"
	default:
		return result, errors.New("unsupported image format")
	}
	if p.File != p.QID+"-"+p.SHA256[:16]+ext {
		return result, errors.New("invalid content-addressed file name")
	}
	result.data = b
	result.key = "movies/posters/" + p.SHA256 + ext
	return result, nil
}

func readManifest(path string) ([]prepared, error) {
	f, e := os.Open(path)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	dec := json.NewDecoder(io.LimitReader(f, 4*1024*1024))
	dec.DisallowUnknownFields()
	var rows []poster
	if e = dec.Decode(&rows); e != nil {
		return nil, e
	}
	var extra any
	if dec.Decode(&extra) != io.EOF {
		return nil, errors.New("trailing manifest data")
	}
	if len(rows) == 0 || len(rows) > 1000 {
		return nil, errors.New("invalid manifest size")
	}
	seen := map[string]bool{}
	sources := map[string]bool{}
	out := make([]prepared, 0, len(rows))
	totalBytes := 0
	for _, p := range rows {
		if seen[p.QID] || sources[p.SourceID] {
			return nil, errors.New("duplicate identity")
		}
		seen[p.QID] = true
		sources[p.SourceID] = true
		r, e := validate(filepath.Dir(path), p)
		if e != nil {
			return nil, fmt.Errorf("%s: %w", p.QID, e)
		}
		totalBytes += len(r.data)
		if totalBytes > 100*1024*1024 {
			return nil, errors.New("archive exceeds per-batch size limit")
		}
		out = append(out, r)
	}
	return out, nil
}

// Only the configured self-hosted public object endpoint is checked.
// Never download third-party metadata or images inside the importer.
func verifyPublic(client *http.Client, p prepared) (bool, error) {
	r, e := client.Get(p.newURL)
	if e != nil {
		return false, e
	}
	defer r.Body.Close()
	if r.StatusCode == http.StatusNotFound {
		return false, nil
	}
	if r.StatusCode != http.StatusOK {
		return false, fmt.Errorf("object verification HTTP %d", r.StatusCode)
	}
	b, e := io.ReadAll(io.LimitReader(r.Body, maxBytes+1))
	if e != nil {
		return false, e
	}
	if !bytes.Equal(b, p.data) {
		return false, errors.New("object bytes do not match archive")
	}
	return true, nil
}

func run(path, env string, apply bool) error {
	rows, e := readManifest(path)
	if e != nil {
		return e
	}
	total := 0
	for _, r := range rows {
		total += len(r.data)
	}
	fmt.Printf("Offline archive verified: %d files, %d bytes\n", len(rows), total)
	if !apply {
		return nil
	}
	if e = godotenv.Load(env); e != nil {
		return errors.New("cannot load configured service environment")
	}
	dsn := os.Getenv("DATABASE_URL")
	u, e := url.Parse(dsn)
	if e != nil || u.Path != "/atoman_prod" || u.Hostname() != "127.0.0.1" {
		return errors.New("refusing unexpected database")
	}
	prefix := strings.TrimRight(os.Getenv("S3_URL_PREFIX"), "/")
	pub, e := url.Parse(prefix)
	if e != nil || pub.Scheme != "https" || pub.User != nil || pub.RawQuery != "" || pub.Fragment != "" || !strings.HasSuffix(pub.Hostname(), ".atoman.org") {
		return errors.New("self-hosted public storage URL required")
	}
	bucket := os.Getenv("S3_BUCKET")
	if bucket == "" {
		return errors.New("object storage bucket not configured")
	}
	db, e := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if e != nil {
		return errors.New("database connection failed")
	}
	sqlDB, e := db.DB()
	if e != nil {
		return errors.New("database pool unavailable")
	}
	defer sqlDB.Close()
	var name string
	if e = db.Raw("SELECT current_database()").Scan(&name).Error; e != nil || name != "atoman_prod" {
		return errors.New("wrong database")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	db = db.WithContext(ctx)
	// All records must already be attached to their verified Commons source.
	for i := range rows {
		p := &rows[i]
		var id model.MovieExternalWorkID
		if e = db.Where("provider=? AND namespace=? AND external_id=?", "wikidata", "work", p.QID).Take(&id).Error; e != nil {
			return fmt.Errorf("%s has no exact work ID", p.QID)
		}
		p.workID = id.WorkID
		p.newURL = prefix + "/" + p.key + "?v=1"
		var count int64
		if e = db.Model(&model.MovieExternalWorkID{}).Where("work_id=? AND provider=? AND namespace=? AND external_id=? AND source_url=?", p.workID, "commons_poster", "file", p.SourceID, p.SourceURL).Count(&count).Error; e != nil || count != 1 {
			return fmt.Errorf("%s lacks verified poster provenance", p.QID)
		}
		var w model.MovieWork
		if e = db.Select("id", "poster_url").Where("id=? AND lifecycle_status=? AND kind=?", p.workID, model.MovieStatusActive, model.MovieKindFilm).Take(&w).Error; e != nil || (w.PosterURL != p.PreviousURL && w.PosterURL != p.newURL) {
			return fmt.Errorf("%s poster has changed; refuse overwrite", p.QID)
		}
	}
	client := &http.Client{Timeout: 12 * time.Second, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
	store, e := storage.InitS3Client()
	if e != nil {
		return errors.New("storage initialization failed")
	}
	group, workCtx := errgroup.WithContext(ctx)
	group.SetLimit(5)
	for _, p := range rows {
		p := p
		group.Go(func() error {
			if err := workCtx.Err(); err != nil {
				return err
			}
			head, err := store.HeadObject(workCtx, &s3.HeadObjectInput{Bucket: aws.String(bucket), Key: aws.String(p.key)})
			if err != nil {
				var failure *smithyhttp.ResponseError
				if !errors.As(err, &failure) || failure.HTTPStatusCode() != http.StatusNotFound {
					return fmt.Errorf("%s object existence check failed", p.QID)
				}
				if err = storage.PutImmutablePublicObject(store, bucket, p.key, p.mime, bytes.NewReader(p.data)); err != nil {
					return fmt.Errorf("%s object upload failed", p.QID)
				}
			} else if aws.ToInt64(head.ContentLength) != int64(len(p.data)) {
				return fmt.Errorf("%s existing object size mismatch", p.QID)
			}
			present := false
			for attempt := 0; attempt < 3; attempt++ {
				present, err = verifyPublic(client, p)
				if err == nil && present {
					break
				}
				if attempt < 2 {
					time.Sleep(time.Second)
				}
			}
			if err != nil || !present {
				return fmt.Errorf("%s public object verification failed", p.QID)
			}
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return err
	}

	changed := 0
	e = db.Transaction(func(tx *gorm.DB) error {
		var locked bool
		if e := tx.Raw("SELECT pg_try_advisory_xact_lock(491806129)").Scan(&locked).Error; e != nil || !locked {
			return errors.New("catalog import lock unavailable")
		}
		for _, p := range rows {
			r := tx.Model(&model.MovieWork{}).Where("id=? AND lifecycle_status=? AND poster_url=?", p.workID, model.MovieStatusActive, p.PreviousURL).Update("poster_url", p.newURL)
			if r.Error != nil {
				return r.Error
			}
			if r.RowsAffected == 0 {
				var count int64
				if e := tx.Model(&model.MovieWork{}).Where("id=? AND lifecycle_status=? AND poster_url=?", p.workID, model.MovieStatusActive, p.newURL).Count(&count).Error; e != nil || count != 1 {
					return fmt.Errorf("%s changed concurrently", p.QID)
				}
			}
			changed += int(r.RowsAffected)
		}
		return nil
	})
	if e != nil {
		return e
	}
	fmt.Printf("Verified and mirrored %d posters to own object storage; %d URLs updated. Original provenance retained.\n", len(rows), changed)
	return nil
}
func main() {
	path := flag.String("manifest", "", "local image archive manifest")
	env := flag.String("env", ".env.dev", "configured service environment")
	apply := flag.Bool("apply", false, "apply only to existing production posters")
	flag.Parse()
	if *path == "" {
		log.Fatal("manifest required")
	}
	if e := run(*path, *env, *apply); e != nil {
		log.Fatal(e)
	}
}
