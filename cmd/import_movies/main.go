package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"atoman/internal/app"
	"atoman/internal/config"
	"atoman/internal/model"
	"atoman/internal/modules/movies"
	"atoman/internal/platform/apperr"
	"atoman/internal/platform/authctx"
	"github.com/google/uuid"
	"github.com/joho/godotenv"
)

func main() {
	env := flag.String("env", ".env.dev", "environment file")
	kind := flag.String("kind", "movie", "movie, tv, or all (all requires -seed-file)")
	seedFile := flag.String("seed-file", "", "validated Wikidata seed JSONL for exact-ID enrichment instead of discovery")
	actor := flag.String("actor", "", "existing active admin UUID")
	start := flag.Int("start-page", 1, "first discovery page")
	pages := flag.Int("pages", 1, "number of discovery pages (max 500)")
	delay := flag.Duration("delay", time.Second, "delay between imports (min 500ms)")
	apply := flag.Bool("apply", false, "actually import; default preview only")
	flag.Parse()
	if (*kind != "movie" && *kind != "tv" && !(*kind == "all" && *seedFile != "")) || *start < 1 || *pages < 1 || *start+*pages-1 > 500 || *delay < 500*time.Millisecond {
		log.Fatal("invalid import options")
	}
	var seedRecords []movies.ExternalMovie
	if *seedFile != "" {
		seeds, err := movies.ReadWikidataSeeds(*seedFile)
		if err != nil {
			log.Fatal(err)
		}
		for _, r := range seeds {
			if r.TMDBID == "" {
				continue
			}
			if *kind != "all" && r.Kind != *kind {
				continue
			}
			n, err := strconv.Atoi(r.TMDBID)
			if err != nil || n <= 0 {
				log.Fatal("invalid TMDB ID in seed")
			}
			seedRecords = append(seedRecords, movies.ExternalMovie{ID: n, Kind: r.Kind, Title: r.Title})
		}
		if len(seedRecords) == 0 {
			log.Fatal("no seed records match the selected kind")
		}
		if !*apply {
			for _, record := range seedRecords {
				fmt.Printf("kind=%s external_id=%d title=%q\n", record.Kind, record.ID, record.Title)
			}
			fmt.Printf("preview: %d exact-ID records; no network or database writes\n", len(seedRecords))
			return
		}
	}
	if err := godotenv.Load(*env); err != nil {
		log.Fatal("cannot load environment file")
	}
	client := movies.TMDBFromEnvironment()
	if client == nil {
		log.Fatal("Set TMDB_READ_ACCESS_TOKEN and ATOMAN_TMDB_AUTHORIZED=true only after verifying license and attribution requirements")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	var svc *movies.Service
	var user authctx.CurrentUser
	if *apply {
		id, err := uuid.Parse(*actor)
		if err != nil {
			log.Fatal("an active administrator UUID is required")
		}
		typ, url := strings.TrimSpace(os.Getenv("DATABASE_TYPE")), strings.TrimSpace(os.Getenv("DATABASE_URL"))
		if typ == "" || url == "" {
			log.Fatal("database configuration missing")
		}
		db, err := app.OpenDB(config.DBConfig{Type: typ, URL: url})
		if err != nil {
			log.Fatal("database connection failed")
		}
		var u model.User
		if err := db.Where("uuid = ? AND is_active = true", id).Take(&u).Error; err != nil || !authctx.RoleAtLeast(u.Role, authctx.RoleAdmin) {
			log.Fatal("actor must be an active administrator")
		}
		svc = movies.NewService(db)
		user = authctx.CurrentUser{ID: u.UUID, Role: u.Role, Username: u.Username}
	}
	successes, failures := 0, 0
	runRecord := func(record movies.ExternalMovie, page int) bool {
		if ctx.Err() != nil {
			return false
		}
		if *apply {
			id, err := svc.ImportTMDB(ctx, client, record.Kind, record.ID, user)
			if err != nil {
				failures++
				log.Printf("page=%d kind=%s external_id=%d error=%v", page, record.Kind, record.ID, err)
				appErr := apperr.FromError(err)
				if appErr.HTTPStatus == 429 || appErr.Code == "movies.provider_auth_failed" || appErr.Code == "movies.provider_error" || appErr.Code == "movies.provider_unconfigured" {
					log.Printf("provider unavailable; stopping without retry storm")
					return false
				}
			} else {
				successes++
				fmt.Printf("page=%d kind=%s external_id=%d work=%s\n", page, record.Kind, record.ID, id)
			}
		} else {
			successes++
			fmt.Printf("page=%d kind=%s external_id=%d title=%q\n", page, record.Kind, record.ID, record.Title)
		}
		timer := time.NewTimer(*delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return false
		case <-timer.C:
			return true
		}
	}
	if *seedFile != "" {
		for _, record := range seedRecords {
			if !runRecord(record, 0) {
				break
			}
		}
	} else {
	discovery:
		for p := *start; p < *start+*pages; p++ {
			records, err := client.Discover(ctx, *kind, p)
			if err != nil {
				log.Fatalf("discovery failed at page %d (restart with -start-page %d): %v", p, p, err)
			}
			if len(records) == 0 {
				break
			}
			for _, record := range records {
				if !runRecord(record, p) {
					break discovery
				}
			}
		}
	}
	log.Printf("completed=%d failed=%d apply=%t", successes, failures, *apply)
	if failures > 0 {
		os.Exit(1)
	}
}
