-- Add source-specific details and verified single seasons in one transaction.
DO $guard$
BEGIN
 IF current_database() NOT IN ('atoman_prod','atoman_movies_bulk_qa') THEN RAISE EXCEPTION 'unexpected database'; END IF;
 IF NOT pg_try_advisory_xact_lock(491806129) THEN RAISE EXCEPTION 'catalog import busy'; END IF;
 IF to_regclass('public.movie_bangumi_episodes') IS NOT NULL OR to_regclass('public.movie_bangumi_people') IS NOT NULL OR to_regclass('public.movie_bangumi_credits') IS NOT NULL OR to_regclass('public.movie_bangumi_seasons') IS NOT NULL THEN RAISE EXCEPTION 'details already initialized'; END IF;
END
$guard$;
SET LOCAL lock_timeout='8s';
SET LOCAL statement_timeout='5min';
CREATE TEMP TABLE stage_seasons(subject_id bigint PRIMARY KEY,season_id uuid UNIQUE NOT NULL,episode_count bigint NOT NULL,release_date varchar(10)) ON COMMIT DROP;
CREATE TEMP TABLE stage_episodes(bangumi_id bigint PRIMARY KEY,subject_id bigint NOT NULL,sort double precision NOT NULL,episode_type bigint NOT NULL,title text,original_title text,airdate varchar(10),runtime_minutes bigint,episode_id uuid UNIQUE) ON COMMIT DROP;
CREATE TEMP TABLE stage_people(bangumi_id bigint PRIMARY KEY,name text NOT NULL,person_kind bigint NOT NULL,wikidata_id text,tmdb_id text,imdb_id text) ON COMMIT DROP;
CREATE TEMP TABLE stage_credits(subject_id bigint,person_id bigint,position bigint,character_id bigint,role text NOT NULL,character_name text,PRIMARY KEY(subject_id,person_id,position,character_id)) ON COMMIT DROP;
\copy stage_seasons FROM 'seasons.csv' WITH (FORMAT csv)
\copy stage_episodes FROM 'episodes.csv' WITH (FORMAT csv)
\copy stage_people FROM 'people.csv' WITH (FORMAT csv)
\copy stage_credits FROM 'credits.csv' WITH (FORMAT csv)
CREATE TABLE public.movie_bangumi_seasons(
 subject_id bigint PRIMARY KEY REFERENCES public.movie_bangumi_matches(bangumi_id) ON DELETE RESTRICT,
 season_id uuid NOT NULL UNIQUE REFERENCES public.movie_seasons(id) ON DELETE RESTRICT,
 episode_count bigint NOT NULL CHECK(episode_count>0), created_at timestamptz, updated_at timestamptz
);
CREATE TABLE public.movie_bangumi_episodes(
 bangumi_id bigint PRIMARY KEY,subject_id bigint NOT NULL REFERENCES public.movie_bangumi_matches(bangumi_id) ON DELETE RESTRICT,
 sort double precision NOT NULL,episode_type bigint NOT NULL,
 title text NOT NULL DEFAULT '', original_title text NOT NULL DEFAULT '',airdate varchar(10) NOT NULL DEFAULT '',
 runtime_minutes bigint,episode_id uuid UNIQUE REFERENCES public.movie_episodes(id) ON DELETE RESTRICT,
 created_at timestamptz,updated_at timestamptz
);
CREATE INDEX idx_movie_bangumi_episodes_subject ON public.movie_bangumi_episodes(subject_id,sort);
CREATE TABLE public.movie_bangumi_people(
 bangumi_id bigint PRIMARY KEY,name text NOT NULL,person_kind bigint NOT NULL,
 wikidata_id text NOT NULL DEFAULT '',tmdb_id text NOT NULL DEFAULT '',imdb_id text NOT NULL DEFAULT '',
 canonical_person_id uuid REFERENCES public.movie_people(id) ON DELETE RESTRICT,
 created_at timestamptz,updated_at timestamptz
);
CREATE INDEX idx_movie_bangumi_people_canonical ON public.movie_bangumi_people(canonical_person_id);
CREATE TABLE public.movie_bangumi_credits(
 subject_id bigint REFERENCES public.movie_bangumi_matches(bangumi_id) ON DELETE RESTRICT,
 person_id bigint REFERENCES public.movie_bangumi_people(bangumi_id) ON DELETE RESTRICT,
 position bigint,character_id bigint,role text NOT NULL,character_name text NOT NULL DEFAULT '',
 created_at timestamptz,updated_at timestamptz,
 PRIMARY KEY(subject_id,person_id,position,character_id)
);
CREATE INDEX idx_movie_bangumi_credits_person ON public.movie_bangumi_credits(person_id);
-- Refuse existing season assignments; do not overwrite or infer their mapping.
CREATE TEMP TABLE accepted_seasons ON COMMIT DROP AS
SELECT s.*,m.work_id
FROM stage_seasons s JOIN public.movie_bangumi_matches m ON m.bangumi_id=s.subject_id AND m.match_status='work_match' AND m.kind='tv'
JOIN public.movie_works w ON w.id=m.work_id AND w.kind='tv' AND w.deleted_at IS NULL AND w.lifecycle_status='active'
WHERE NOT EXISTS(SELECT 1 FROM public.movie_seasons x WHERE x.work_id=w.id)
AND s.episode_count=(SELECT count(*) FROM stage_episodes e WHERE e.subject_id=s.subject_id AND e.episode_type=0 AND e.episode_id IS NOT NULL)
AND NOT EXISTS (SELECT 1 FROM stage_episodes e WHERE e.subject_id=s.subject_id AND e.episode_type=0 AND (e.sort<>trunc(e.sort) OR e.sort<1 OR e.sort>s.episode_count))
AND s.episode_count=(SELECT count(DISTINCT sort) FROM stage_episodes e WHERE e.subject_id=s.subject_id AND e.episode_type=0);
DO $checks$
BEGIN
 IF EXISTS(SELECT 1 FROM accepted_seasons GROUP BY work_id HAVING count(*)>1) THEN RAISE EXCEPTION 'ambiguous single season'; END IF;
END
$checks$;
INSERT INTO public.movie_seasons(id,created_at,updated_at,work_id,number,title,description,release_date,poster_url,lifecycle_status)
SELECT season_id,now(),now(),work_id,1,'','',coalesce(release_date,''),'','active' FROM accepted_seasons;
INSERT INTO public.movie_bangumi_seasons(subject_id,season_id,episode_count,created_at,updated_at)
SELECT subject_id,season_id,episode_count,now(),now() FROM accepted_seasons;
INSERT INTO public.movie_episodes(id,created_at,updated_at,season_id,number,title,release_date,runtime_minutes,lifecycle_status)
SELECT e.episode_id,now(),now(),s.season_id,e.sort::bigint,'',coalesce(e.airdate,''),e.runtime_minutes,'active'
FROM stage_episodes e JOIN accepted_seasons s ON s.subject_id=e.subject_id
WHERE e.episode_type=0 AND e.episode_id IS NOT NULL;
INSERT INTO public.movie_bangumi_episodes(bangumi_id,subject_id,sort,episode_type,title,original_title,airdate,runtime_minutes,episode_id,created_at,updated_at)
SELECT e.bangumi_id,e.subject_id,e.sort,e.episode_type,coalesce(e.title,''),coalesce(e.original_title,''),coalesce(e.airdate,''),e.runtime_minutes,p.id,now(),now()
FROM stage_episodes e JOIN public.movie_bangumi_matches m ON m.bangumi_id=e.subject_id AND m.match_status IN ('work_match','series_reference')
LEFT JOIN public.movie_episodes p ON p.id=e.episode_id;
-- Preserve source-specific people and organizations. Only attach canonical identities
-- via a unique shared external ID; never deduplicate or link by names.
WITH used_people AS (
 SELECT DISTINCT c.person_id FROM stage_credits c JOIN public.movie_bangumi_matches m ON m.bangumi_id=c.subject_id AND m.match_status IN ('work_match','series_reference')
), candidate_links AS (
 SELECT DISTINCT p.bangumi_id,e.person_id
 FROM stage_people p JOIN used_people u ON u.person_id=p.bangumi_id
 JOIN public.movie_person_external_ids e ON e.deleted_at IS NULL AND ((e.provider='wikidata' AND e.external_id=p.wikidata_id) OR (e.provider='tmdb' AND e.external_id=p.tmdb_id) OR (e.provider='imdb' AND e.external_id=p.imdb_id))
 JOIN public.movie_people cp ON cp.id=e.person_id AND cp.deleted_at IS NULL AND cp.lifecycle_status='active'
 WHERE p.person_kind=1
), unique_links AS (
 SELECT bangumi_id, (array_agg(person_id))[1] AS canonical_person_id FROM candidate_links GROUP BY bangumi_id HAVING count(*)=1
), unambiguous_links AS (
 SELECT l.* FROM unique_links l JOIN stage_people p ON p.bangumi_id=l.bangumi_id
 WHERE l.canonical_person_id IN (SELECT canonical_person_id FROM unique_links GROUP BY canonical_person_id HAVING count(*)=1)
 AND NOT EXISTS (
   SELECT 1 FROM public.movie_person_external_ids e WHERE e.person_id=l.canonical_person_id AND e.deleted_at IS NULL
   AND ((e.provider='wikidata' AND coalesce(p.wikidata_id,'')<>'' AND e.external_id<>p.wikidata_id)
     OR (e.provider='tmdb' AND coalesce(p.tmdb_id,'')<>'' AND e.external_id<>p.tmdb_id)
     OR (e.provider='imdb' AND coalesce(p.imdb_id,'')<>'' AND e.external_id<>p.imdb_id))
 )
)
INSERT INTO public.movie_bangumi_people(bangumi_id,name,person_kind,wikidata_id,tmdb_id,imdb_id,canonical_person_id,created_at,updated_at)
SELECT p.bangumi_id,p.name,p.person_kind,coalesce(p.wikidata_id,''),coalesce(p.tmdb_id,''),coalesce(p.imdb_id,''),l.canonical_person_id,now(),now()
FROM stage_people p JOIN used_people u ON u.person_id=p.bangumi_id LEFT JOIN unambiguous_links l ON l.bangumi_id=p.bangumi_id;
INSERT INTO public.movie_bangumi_credits(subject_id,person_id,position,character_id,role,character_name,created_at,updated_at)
SELECT c.subject_id,c.person_id,c.position,c.character_id,c.role,coalesce(c.character_name,''),now(),now()
FROM stage_credits c JOIN public.movie_bangumi_matches m ON m.bangumi_id=c.subject_id AND m.match_status IN ('work_match','series_reference')
JOIN public.movie_bangumi_people p ON p.bangumi_id=c.person_id;
DO $verify$
BEGIN
 IF (SELECT count(*) FROM public.movie_bangumi_seasons)<>(SELECT count(*) FROM accepted_seasons) THEN RAISE EXCEPTION 'season count mismatch'; END IF;
 IF (SELECT count(*) FROM public.movie_bangumi_episodes WHERE episode_id IS NOT NULL)<>(SELECT coalesce(sum(episode_count),0) FROM accepted_seasons) THEN RAISE EXCEPTION 'canonical episode count mismatch'; END IF;
 IF (SELECT count(*) FROM public.movie_bangumi_episodes)<>(SELECT count(*) FROM stage_episodes e JOIN public.movie_bangumi_matches m ON m.bangumi_id=e.subject_id AND m.match_status IN ('work_match','series_reference')) THEN RAISE EXCEPTION 'source episode count mismatch'; END IF;
 IF (SELECT count(*) FROM public.movie_bangumi_credits)<>(SELECT count(*) FROM stage_credits c JOIN public.movie_bangumi_matches m ON m.bangumi_id=c.subject_id AND m.match_status IN ('work_match','series_reference')) THEN RAISE EXCEPTION 'source credit count mismatch'; END IF;
 IF EXISTS(SELECT 1 FROM public.movie_bangumi_episodes e JOIN public.movie_bangumi_matches m ON m.bangumi_id=e.subject_id WHERE m.match_status='review') THEN RAISE EXCEPTION 'unapproved episode source'; END IF;
END
$verify$;
SELECT (SELECT count(*) FROM public.movie_bangumi_seasons) AS formal_seasons,(SELECT count(*) FROM public.movie_bangumi_episodes WHERE episode_id IS NOT NULL) AS formal_episodes,(SELECT count(*) FROM public.movie_bangumi_episodes) AS source_episodes,(SELECT count(*) FROM public.movie_bangumi_people) AS source_people,(SELECT count(*) FROM public.movie_bangumi_people WHERE canonical_person_id IS NOT NULL) AS linked_people,(SELECT count(*) FROM public.movie_bangumi_credits) AS source_credits;
