// Import a manually verified, local licensed cover archive. No remote metadata calls.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"atoman/internal/model"
	"atoman/internal/modules/movies"
	"atoman/internal/platform/authctx"
	"atoman/internal/storage"
	"github.com/google/uuid"
	"github.com/joho/godotenv"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type row struct {
	QID       string `json:"qid"`
	File      string `json:"file"`
	SHA       string `json:"sha256"`
	Bytes     int    `json:"bytes"`
	Credit    string `json:"credit"`
	Source    string `json:"source"`
	License   string `json:"license"`
	Proof     string `json:"proof"`
	SourceSHA string `json:"source_sha256"`
}

var qid = regexp.MustCompile(`^Q[1-9][0-9]*$`)

func run(path, env string, apply bool) error {
	raw, e := os.ReadFile(path)
	if e != nil {
		return e
	}
	var rows []row
	if e = json.Unmarshal(raw, &rows); e != nil || len(rows) == 0 || len(rows) > 100 {
		return fmt.Errorf("invalid manifest")
	}
	seen := map[string]bool{}
	type prepared struct {
		row
		Data []byte
	}
	data := []prepared{}
	for _, r := range rows {
		if !qid.MatchString(r.QID) || seen[r.QID] || filepath.Base(r.File) != r.File || r.File == "." || r.File == ".." || !strings.HasSuffix(r.File, ".jpg") || r.Bytes < 1 || r.Bytes > 2<<20 || r.Credit == "" || r.Proof == "" || !strings.HasPrefix(r.Source, "https://commons.wikimedia.org/wiki/File:") {
			return fmt.Errorf("invalid source row")
		}
		switch r.License {
		case "CC BY-SA 4.0", "CC BY 3.0", "CC BY 4.0", "Public domain", "CC0":
		default:
			return fmt.Errorf("unapproved license")
		}
		b, e := os.ReadFile(filepath.Join(filepath.Dir(path), r.File))
		if e != nil {
			return e
		}
		h := sha256.Sum256(b)
		if len(b) != r.Bytes || hex.EncodeToString(h[:]) != r.SHA {
			return fmt.Errorf("cover hash mismatch: %s", r.QID)
		}
		proof, e := os.ReadFile(filepath.Join(filepath.Dir(path), r.File+".html"))
		if e != nil {
			return e
		}
		ph := sha256.Sum256(proof)
		if hex.EncodeToString(ph[:]) != r.SourceSHA {
			return fmt.Errorf("source hash mismatch: %s", r.QID)
		}
		seen[r.QID] = true
		data = append(data, prepared{r, b})
	}
	if e = godotenv.Load(env); e != nil {
		return fmt.Errorf("cannot load configured runtime environment")
	}
	dsn := os.Getenv("DATABASE_URL")
	u, e := url.Parse(dsn)
	if e != nil || u.Path != "/atoman_prod" || u.Hostname() != "127.0.0.1" {
		return fmt.Errorf("unexpected database")
	}
	db, e := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if e != nil {
		return fmt.Errorf("database unavailable")
	}
	var owners []model.User
	if e = db.Where("role='owner' AND is_active=true").Find(&owners).Error; e != nil || len(owners) != 1 {
		return fmt.Errorf("owner must be unique")
	}
	owner := authctx.CurrentUser{ID: owners[0].UUID, Role: owners[0].Role}
	var count int64
	if e = db.Model(&model.MovieWork{}).Where("lifecycle_status='active'").Count(&count).Error; e != nil || count != 1091 {
		return fmt.Errorf("unexpected active catalog scope")
	}
	type target struct {
		prepared
		Work     model.MovieWork
		Revision uuid.UUID
	}
	targets := []target{}
	for _, r := range data {
		var link model.MovieExternalWorkID
		var w model.MovieWork
		var rev model.Revision
		if e = db.Where("provider='wikidata' AND namespace='work' AND external_id=?", r.QID).Take(&link).Error; e != nil {
			return fmt.Errorf("exact QID not found: %s", r.QID)
		}
		if e = db.Where("id=? AND lifecycle_status='active'", link.WorkID).Take(&w).Error; e != nil || w.PosterURL != "" {
			return fmt.Errorf("inactive or already has cover: %s", r.QID)
		}
		if e = db.Where("content_type='movie_work' AND content_id=? AND is_current=true AND status='approved'", w.ID).Take(&rev).Error; e != nil {
			return fmt.Errorf("current revision unavailable: %s", r.QID)
		}
		targets = append(targets, target{r, w, rev.ID})
		fmt.Printf("Verified input: %s %s %s\n", r.QID, w.Title, r.License)
	}
	if !apply {
		return nil
	}
	store, e := storage.InitS3Client()
	if e != nil {
		return fmt.Errorf("storage unavailable")
	}
	service := movies.NewService(db).WithPosterStore(store)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	for _, t := range targets {
		_, e = service.SavePoster(ctx, t.Work.ID, owner, movies.PosterInput{ImageData: "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(t.Data), Credit: t.Credit, RightsConfirmed: true, BaseRevision: &t.Revision})
		if e != nil {
			return fmt.Errorf("import failed for %s: %w", t.QID, e)
		}
		fmt.Printf("Imported %s %s\n", t.QID, t.Work.Title)
	}
	return nil
}
func main() {
	path := flag.String("manifest", "", "verified local manifest")
	env := flag.String("env", "/etc/atoman/backend.env", "existing runtime environment")
	apply := flag.Bool("apply", false, "apply verified local covers")
	flag.Parse()
	if *path == "" {
		log.Fatal("manifest required")
	}
	if e := run(*path, *env, *apply); e != nil {
		log.Fatal(e)
	}
}
