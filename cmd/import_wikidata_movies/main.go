package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"strings"

	"atoman/internal/app"
	"atoman/internal/config"
	"atoman/internal/model"
	"atoman/internal/modules/movies"
	"atoman/internal/platform/authctx"
	"github.com/google/uuid"
	"github.com/joho/godotenv"
)

func main() {
	env := flag.String("env", ".env.dev", "environment file")
	input := flag.String("input", "", "normalized Wikidata JSONL")
	actor := flag.String("actor", "", "existing active administrator UUID")
	apply := flag.Bool("apply", false, "write to configured database; default preview")
	flag.Parse()
	if *input == "" {
		log.Fatal("input is required")
	}
	records, err := movies.ReadWikidataSeeds(*input)
	if err != nil {
		log.Fatal(err)
	}
	if !*apply {
		fmt.Printf("preview: %d records; no database writes\n", len(records))
		return
	}
	if err := godotenv.Load(*env); err != nil {
		log.Fatal("cannot load environment")
	}
	id, err := uuid.Parse(*actor)
	if err != nil {
		log.Fatal("invalid actor UUID")
	}
	dbType, dbURL := strings.TrimSpace(os.Getenv("DATABASE_TYPE")), strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if dbType == "" || dbURL == "" {
		log.Fatal("database configuration missing")
	}
	db, err := app.OpenDB(config.DBConfig{Type: dbType, URL: dbURL})
	if err != nil {
		log.Fatal("cannot open configured database")
	}
	var u model.User
	if err := db.Where("uuid = ? AND is_active = true", id).Take(&u).Error; err != nil || !authctx.RoleAtLeast(u.Role, authctx.RoleAdmin) {
		log.Fatal("active administrator required")
	}
	svc := movies.NewService(db)
	user := authctx.CurrentUser{ID: u.UUID, Username: u.Username, Role: u.Role}
	created, existing, failed := 0, 0, 0
	for _, r := range records {
		id, newWork, err := svc.ImportWikidata(context.Background(), r, user)
		if err != nil {
			failed++
			log.Printf("qid=%s failed=%v", r.QID, err)
			continue
		}
		if newWork {
			created++
		} else {
			existing++
		}
		fmt.Printf("qid=%s work=%s created=%t\n", r.QID, id, newWork)
	}
	fmt.Printf("records=%d created=%d existing=%d failed=%d\n", len(records), created, existing, failed)
	if failed > 0 {
		os.Exit(1)
	}
}
