// import_oracle copies the audited read-only OracleGraph corpus into PostgreSQL.
// Runtime API code never opens SQLite. Default mode validates the source only.
package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"atoman/internal/app"
	"atoman/internal/config"
	"atoman/internal/migrations"
	"github.com/jackc/pgx/v5"
	"github.com/joho/godotenv"
	_ "modernc.org/sqlite"
)

type auditDoc struct {
	Candidates []struct {
		Label        string `json:"label"`
		Rank         int    `json:"pool_rank"`
		Occurrences  int    `json:"count_occurrences"`
		Documents    int    `json:"distinct_image_records"`
		Sentences    int    `json:"distinct_sentence_groups"`
		SourceChecks struct {
			Sampled  int `json:"sampled_image_patches"`
			InBounds int `json:"bbox_in_bounds"`
		} `json:"source_checks"`
	} `json:"candidates"`
}
type parallelDoc struct {
	Items []struct {
		Label     string `json:"label"`
		Count     int    `json:"comparison_count"`
		Parallels []struct {
			Label      string   `json:"comparison_label"`
			References []string `json:"reference_transcriptions_unverified"`
			Matches    int      `json:"matching_distinct_neighbour_patterns"`
			Pairs      []struct {
				Target     string `json:"target_token"`
				Comparison string `json:"comparison_token"`
			} `json:"evidence_pairs"`
		} `json:"top_parallels"`
	} `json:"items"`
}
type curriculumDoc struct {
	Items []struct {
		ID string `json:"id"`
	} `json:"items"`
	IDs map[string][]string `json:"ids"`
}

func readJSON(path string, dst any) error {
	b, e := os.ReadFile(path)
	if e != nil {
		return e
	}
	return json.Unmarshal(b, dst)
}
func count(db *sql.DB, q string) (int, error) { var n int; e := db.QueryRow(q).Scan(&n); return n, e }
func checkCounts(index, source *sql.DB) error {
	for _, t := range []struct {
		db    *sql.DB
		table string
		n     int
	}{{index, "entries", 37976}, {index, "samples", 260391}, {source, "obimd_documents", 10077}, {source, "obimd_sentences", 21941}, {source, "obimd_tokens", 115319}} {
		n, e := count(t.db, "SELECT count(*) FROM "+t.table)
		if e != nil {
			return e
		}
		if n != t.n {
			return fmt.Errorf("%s count %d expected %d", t.table, n, t.n)
		}
		fmt.Printf("%s: %d\n", t.table, n)
	}
	return nil
}
func openRO(path string) (*sql.DB, error) {
	if _, e := os.Stat(path); e != nil {
		return nil, e
	}
	db, e := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if e != nil {
		return nil, e
	}
	db.SetMaxOpenConns(2)
	return db, nil
}

type sourceRows struct {
	rows   *sql.Rows
	course map[string]int
	extra  bool
	err    error
	n      int
}

func (r *sourceRows) Next() bool { return r.rows.Next() }
func (r *sourceRows) Values() ([]any, error) {
	cols, e := r.rows.Columns()
	if e != nil {
		return nil, e
	}
	v := make([]any, len(cols))
	ptr := make([]any, len(cols))
	for i := range v {
		ptr[i] = &v[i]
	}
	if e = r.rows.Scan(ptr...); e != nil {
		return nil, e
	}
	for i, x := range v {
		if b, ok := x.([]byte); ok {
			v[i] = string(b)
		}
	}
	if r.extra {
		id, ok := v[0].(string)
		if !ok {
			return nil, errors.New("invalid entry id")
		}
		v = append(v, r.course[id])
	}
	r.n++
	return v, nil
}
func (r *sourceRows) Err() error { return r.rows.Err() }
func copyRows(ctx context.Context, tx pgx.Tx, db *sql.DB, table, query string, cols []string, course map[string]int) (int64, error) {
	rows, e := db.QueryContext(ctx, query)
	if e != nil {
		return 0, e
	}
	defer rows.Close()
	n, e := tx.CopyFrom(ctx, pgx.Identifier{table}, cols, &sourceRows{rows: rows, course: course, extra: course != nil})
	if e != nil {
		return n, fmt.Errorf("%s: %w", table, e)
	}
	fmt.Printf("copied %s: %d\n", table, n)
	return n, nil
}
func research(root string, idx *sql.DB) ([][]any, error) {
	var audit auditDoc
	var parallel parallelDoc
	if e := readJSON(filepath.Join(root, "reports/provenance_review_v1.json"), &audit); e != nil {
		return nil, e
	}
	if e := readJSON(filepath.Join(root, "reports/context_parallels_v1.json"), &parallel); e != nil {
		return nil, e
	}
	if len(audit.Candidates) != 30 {
		return nil, errors.New("unexpected research candidate count")
	}
	rows := [][]any{}
	pairCount := 0
	for _, c := range audit.Candidates {
		id := "o:" + c.Label
		var status string
		if e := idx.QueryRow("SELECT status FROM entries WHERE id=?", id).Scan(&status); e != nil || status != "no_reference" {
			return nil, fmt.Errorf("candidate identity mismatch %s", id)
		}
		pairs := []map[string]any{}
		comparisons := 0
		for _, p := range parallel.Items {
			if p.Label != c.Label {
				continue
			}
			comparisons = p.Count
			for i, other := range p.Parallels {
				if i >= 3 {
					break
				}
				if len(other.Pairs) == 0 {
					continue
				}
				e := other.Pairs[0]
				otherID := "o:" + other.Label
				var a, b int
				if err := idx.QueryRow("SELECT ordinal FROM samples WHERE entry_id=? AND token_id=?", id, e.Target).Scan(&a); err != nil {
					return nil, err
				}
				if err := idx.QueryRow("SELECT ordinal FROM samples WHERE entry_id=? AND token_id=?", otherID, e.Comparison).Scan(&b); err != nil {
					return nil, err
				}
				pairs = append(pairs, map[string]any{"comparison_id": otherID, "references": other.References, "patterns": other.Matches, "target_token": e.Target, "target_ordinal": a, "comparison_token": e.Comparison, "comparison_ordinal": b})
				pairCount++
			}
		}
		payload := map[string]any{"id": id, "label": c.Label, "rank": c.Rank, "occurrences": c.Occurrences, "documents": c.Documents, "sentences": c.Sentences, "comparison_count": comparisons, "sampled": c.SourceChecks.Sampled, "in_bounds": c.SourceChecks.InBounds, "pairs": pairs, "identity_verified": false, "decipherment_verified": false, "snapshot_date": "2026-11-22"}
		data, e := json.Marshal(payload)
		if e != nil {
			return nil, e
		}
		rows = append(rows, []any{id, c.Rank, string(data)})
	}
	if pairCount != 64 {
		return nil, fmt.Errorf("expected 64 comparison links, got %d", pairCount)
	}
	fmt.Printf("research candidates: %d; evidence pairs: %d\n", len(rows), pairCount)
	return rows, nil
}
func run() error {
	root := flag.String("source", "/opt/oraclegraph/OracleGraph", "read-only source directory")
	env := flag.String("env", "", "dotenv file for explicit PostgreSQL import")
	apply := flag.Bool("apply", false, "apply additive import to an empty oracle catalog")
	flag.Parse()
	index, e := openRO(filepath.Join(*root, "data/oraclegraph_public_catalog_v1.sqlite3"))
	if e != nil {
		return e
	}
	defer index.Close()
	source, e := openRO(filepath.Join(*root, "data/oraclegraph.sqlite3"))
	if e != nil {
		return e
	}
	defer source.Close()
	if e = checkCounts(index, source); e != nil {
		return e
	}
	var course curriculumDoc
	if e = readJSON(filepath.Join(*root, "data/oraclegraph_study_curriculum_v1.json"), &course); e != nil {
		return e
	}
	if len(course.Items) != 500 || len(course.IDs["intro"]) != 13 || len(course.IDs["essential"]) != 120 || len(course.IDs["frequent"]) != 500 {
		return errors.New("invalid curriculum")
	}
	order := map[string]int{}
	for i, x := range course.Items {
		if _, ok := order[x.ID]; ok {
			return errors.New("duplicate course id")
		}
		if x.ID != course.IDs["frequent"][i] || i < 13 && x.ID != course.IDs["intro"][i] || i < 120 && x.ID != course.IDs["essential"][i] {
			return errors.New("invalid curriculum ordering")
		}
		order[x.ID] = i + 1
		var status string
		if e = index.QueryRow("SELECT status FROM entries WHERE id=?", x.ID).Scan(&status); e != nil || status != "editorial_reference" {
			return errors.New("invalid course entry")
		}
	}
	candidates, e := research(*root, index)
	if e != nil {
		return e
	}
	fmt.Printf("course: %d entries\n", len(order))
	if !*apply {
		fmt.Println("preview only: no PostgreSQL writes")
		return nil
	}
	if *env != "" {
		if e = godotenv.Load(*env); e != nil {
			return errors.New("unable to load configured environment file")
		}
	}
	url := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if url == "" {
		return errors.New("DATABASE_URL required")
	}
	// Additive migration on the configured target; no shared tables are modified.
	db, e := app.OpenDB(config.DBConfig{Type: "postgres", URL: url})
	if e != nil {
		return errors.New("PostgreSQL connection failed")
	}
	sqldb, e := db.DB()
	if e != nil {
		return e
	}
	defer sqldb.Close()
	if e = migrations.RunOracleMigration(db); e != nil {
		return e
	}
	ctx := context.Background()
	conn, e := pgx.Connect(ctx, url)
	if e != nil {
		return errors.New("PostgreSQL copy connection failed")
	}
	defer conn.Close(ctx)
	return importCorpus(ctx, conn, index, source, order, candidates)
}

func importCorpus(ctx context.Context, conn *pgx.Conn, index, source *sql.DB, order map[string]int, candidates [][]any) error {
	tx, e := conn.Begin(ctx)
	if e != nil {
		return e
	}
	defer tx.Rollback(ctx)
	if _, e = tx.Exec(ctx, "SELECT pg_advisory_xact_lock(2026120201)"); e != nil {
		return e
	}
	var existing int64
	if e = tx.QueryRow(ctx, "SELECT count(*) FROM oracle_entries").Scan(&existing); e != nil {
		return e
	}
	if existing != 0 {
		return fmt.Errorf("refusing to overwrite existing catalog (%d entries)", existing)
	}
	tables := []struct {
		db           *sql.DB
		table, query string
		cols         []string
		order        map[string]int
	}{
		{index, "oracle_entries", "SELECT id,origin,partition,status,label,display,reference_json,image_count,occurrence_count,document_count,note,search_blob FROM entries", strings.Fields("id origin partition status label display reference_json image_count occurrence_count document_count note search_blob course_order"), order},
		{index, "oracle_samples", "SELECT entry_id,ordinal,coalesce(member,''),coalesce(token_id,''),coalesce(document_id,''),coalesce(bbox,''),coalesce(rubbing_name,''),coalesce(sentence_id,''),coalesce(source_prefix,'') FROM samples", strings.Fields("entry_id ordinal member token_id document_id bbox rubbing_name sentence_id source_prefix"), nil},
		{index, "oracle_reference_terms", "SELECT term,entry_id FROM reference_terms", strings.Fields("term entry_id"), nil},
		{source, "oracle_documents", "SELECT document_id,rubbing_name,rubbing_path,facsimile_path FROM obimd_documents", strings.Fields("document_id rubbing_name rubbing_path facsimile_path"), nil},
		{source, "oracle_sentences", "SELECT sentence_id,document_id,group_category,token_count FROM obimd_sentences", strings.Fields("sentence_id document_id group_category token_count"), nil},
		{source, "oracle_tokens", "SELECT t.token_id,t.sentence_id,t.token_index,t.order_number,coalesce(t.label,''),coalesce(t.sublabel,''),t.bbox,coalesce(r.reference_transcriptions,'[]') FROM obimd_tokens t LEFT JOIN obimd_reference r ON r.label=t.label", strings.Fields("token_id sentence_id token_index order_number label sublabel bbox reference_json"), nil},
	}
	for _, t := range tables {
		if _, e = copyRows(ctx, tx, t.db, t.table, t.query, t.cols, t.order); e != nil {
			return e
		}
	}
	if n, e := tx.CopyFrom(ctx, pgx.Identifier{"oracle_research_candidates"}, strings.Fields("entry_id rank payload"), pgx.CopyFromRows(candidates)); e != nil || n != 30 {
		return fmt.Errorf("research copy: %d %v", n, e)
	}
	for _, q := range []struct {
		sql string
		n   int64
	}{{"SELECT count(*) FROM oracle_entries", 37976}, {"SELECT count(*) FROM oracle_samples", 260391}, {"SELECT count(*) FROM oracle_tokens", 115319}, {"SELECT count(*) FROM oracle_entries WHERE course_order>0", 500}, {"SELECT count(*) FROM oracle_research_candidates", 30}} {
		var n int64
		if e = tx.QueryRow(ctx, q.sql).Scan(&n); e != nil || n != q.n {
			return fmt.Errorf("verification failed: %s got %d", q.sql, n)
		}
	}
	if e = tx.Commit(ctx); e != nil {
		return e
	}
	fmt.Println("verified and committed OracleGraph PostgreSQL corpus")
	return nil
}
func main() {
	if e := run(); e != nil {
		log.Fatal(e)
	}
}
