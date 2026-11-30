package migrations

import "gorm.io/gorm"

func migrateMoviesBangumiDetails(db *gorm.DB) error {
	return db.Exec(`CREATE TABLE IF NOT EXISTS movie_bangumi_seasons(
 subject_id bigint PRIMARY KEY REFERENCES movie_bangumi_matches(bangumi_id) ON DELETE RESTRICT,
 season_id uuid NOT NULL UNIQUE REFERENCES movie_seasons(id) ON DELETE RESTRICT,
 episode_count bigint NOT NULL CHECK(episode_count>0), created_at timestamptz, updated_at timestamptz
);
CREATE TABLE IF NOT EXISTS movie_bangumi_episodes(
 bangumi_id bigint PRIMARY KEY,subject_id bigint NOT NULL REFERENCES movie_bangumi_matches(bangumi_id) ON DELETE RESTRICT,
 sort double precision NOT NULL,episode_type bigint NOT NULL,
 title text NOT NULL DEFAULT '', original_title text NOT NULL DEFAULT '',airdate varchar(10) NOT NULL DEFAULT '',
 runtime_minutes bigint,episode_id uuid UNIQUE REFERENCES movie_episodes(id) ON DELETE RESTRICT,
 created_at timestamptz,updated_at timestamptz
);
CREATE INDEX IF NOT EXISTS idx_movie_bangumi_episodes_subject ON movie_bangumi_episodes(subject_id,sort);
CREATE TABLE IF NOT EXISTS movie_bangumi_people(
 bangumi_id bigint PRIMARY KEY,name text NOT NULL,person_kind bigint NOT NULL,
 wikidata_id text NOT NULL DEFAULT '',tmdb_id text NOT NULL DEFAULT '',imdb_id text NOT NULL DEFAULT '',
 canonical_person_id uuid REFERENCES movie_people(id) ON DELETE RESTRICT,
 created_at timestamptz,updated_at timestamptz
);
CREATE INDEX IF NOT EXISTS idx_movie_bangumi_people_canonical ON movie_bangumi_people(canonical_person_id);
CREATE TABLE IF NOT EXISTS movie_bangumi_credits(
 subject_id bigint REFERENCES movie_bangumi_matches(bangumi_id) ON DELETE RESTRICT,
 person_id bigint REFERENCES movie_bangumi_people(bangumi_id) ON DELETE RESTRICT,
 position bigint,character_id bigint,role text NOT NULL,character_name text NOT NULL DEFAULT '',
 created_at timestamptz,updated_at timestamptz,
 PRIMARY KEY(subject_id,person_id,position,character_id)
);
CREATE INDEX IF NOT EXISTS idx_movie_bangumi_credits_person ON movie_bangumi_credits(person_id);
`).Error
}
