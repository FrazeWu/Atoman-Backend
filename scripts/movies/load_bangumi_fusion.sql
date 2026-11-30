-- Source-only enrichment. Execute as one transaction; no overwrite of works.
DO $guard$
BEGIN
 IF current_database() NOT IN ('atoman_prod','atoman_movies_bulk_qa') THEN RAISE EXCEPTION 'unexpected database'; END IF;
 IF NOT pg_try_advisory_xact_lock(491806129) THEN RAISE EXCEPTION 'catalog import busy'; END IF;
 IF to_regclass('public.movie_bangumi_matches') IS NOT NULL THEN RAISE EXCEPTION 'source table already exists; refuse first load'; END IF;
 IF to_regclass('public.movie_works') IS NULL OR to_regclass('public.movie_external_work_ids') IS NULL THEN RAISE EXCEPTION 'catalog schema missing'; END IF;
END
$guard$;
SET LOCAL lock_timeout='8s';
SET LOCAL statement_timeout='5min';
CREATE TEMP TABLE incoming_bangumi(
 bangumi_id bigint PRIMARY KEY, qid text NOT NULL, kind varchar(8) NOT NULL,
 match_status text NOT NULL, match_reason text NOT NULL, source_title text, original_title text,
 chinese_title text, source_release_date text, source_summary text, episode_count bigint NOT NULL, credit_count bigint NOT NULL,
 source_url text NOT NULL, source_license text NOT NULL, archive_version text NOT NULL
) ON COMMIT DROP;
\copy incoming_bangumi FROM 'matches.csv' WITH (FORMAT csv)
CREATE TABLE public.movie_bangumi_matches(
 bangumi_id bigint PRIMARY KEY, work_id uuid NOT NULL, qid text NOT NULL, kind varchar(8) NOT NULL,
 match_status text NOT NULL, match_reason text NOT NULL, source_title text NOT NULL,
 original_title text NOT NULL DEFAULT '', chinese_title text NOT NULL DEFAULT '',
 source_release_date text NOT NULL DEFAULT '', source_summary text NOT NULL DEFAULT '',
 episode_count bigint NOT NULL DEFAULT 0, credit_count bigint NOT NULL DEFAULT 0,
 source_url text NOT NULL, source_license text NOT NULL, archive_version text NOT NULL,
 created_at timestamptz, updated_at timestamptz,
 CONSTRAINT fk_movie_bangumi_matches_work FOREIGN KEY(work_id) REFERENCES public.movie_works(id) ON DELETE RESTRICT,
 CONSTRAINT chk_movie_bangumi_kind CHECK(kind IN ('movie','tv')),
 CONSTRAINT chk_movie_bangumi_status CHECK(match_status IN ('work_match','series_reference','review')),
 CONSTRAINT chk_movie_bangumi_episodes CHECK(episode_count>=0),
 CONSTRAINT chk_movie_bangumi_credits CHECK(credit_count>=0)
);
CREATE INDEX idx_movie_bangumi_work ON public.movie_bangumi_matches(work_id);
CREATE INDEX idx_movie_bangumi_status ON public.movie_bangumi_matches(match_status);
INSERT INTO public.movie_bangumi_matches(
 bangumi_id,work_id,qid,kind,match_status,match_reason,source_title,original_title,chinese_title,source_release_date,source_summary,episode_count,credit_count,source_url,source_license,archive_version,created_at,updated_at
)
SELECT i.bangumi_id,w.id,i.qid,i.kind,i.match_status,i.match_reason,coalesce(i.source_title,''),coalesce(i.original_title,''),coalesce(i.chinese_title,''),coalesce(i.source_release_date,''),coalesce(i.source_summary,''),i.episode_count,i.credit_count,i.source_url,i.source_license,i.archive_version,now(),now()
FROM incoming_bangumi i
JOIN public.movie_external_work_ids e ON e.provider='wikidata' AND e.namespace='work' AND e.external_id=i.qid AND e.deleted_at IS NULL
JOIN public.movie_works w ON w.id=e.work_id AND w.kind=i.kind AND w.deleted_at IS NULL AND w.lifecycle_status='active';
DO $verify$
BEGIN
 IF EXISTS(SELECT 1 FROM public.movie_bangumi_matches WHERE source_url <> 'https://bgm.tv/subject/'||bangumi_id::text OR source_license <> 'CC BY-SA (per Bangumi copyright statement)') THEN RAISE EXCEPTION 'invalid source attribution'; END IF;
 IF EXISTS(SELECT 1 FROM public.movie_bangumi_matches WHERE match_status='work_match' GROUP BY work_id HAVING count(*)>1) THEN RAISE EXCEPTION 'multiple authoritative matches'; END IF;
 IF (SELECT count(*) FROM public.movie_bangumi_matches)<>(SELECT count(*) FROM incoming_bangumi i JOIN public.movie_external_work_ids e ON e.provider='wikidata' AND e.namespace='work' AND e.external_id=i.qid AND e.deleted_at IS NULL JOIN public.movie_works w ON w.id=e.work_id AND w.kind=i.kind AND w.lifecycle_status='active' AND w.deleted_at IS NULL) THEN RAISE EXCEPTION 'unexpected insert count'; END IF;
END
$verify$;
SELECT kind,match_status,count(*) AS subjects,count(*) FILTER(WHERE chinese_title<>'') AS chinese_titles,count(*) FILTER(WHERE source_summary<>'') AS summaries FROM public.movie_bangumi_matches GROUP BY kind,match_status ORDER BY kind,match_status;
SELECT count(*) AS missing_production_target FROM incoming_bangumi i WHERE NOT EXISTS(SELECT 1 FROM public.movie_bangumi_matches m WHERE m.bangumi_id=i.bangumi_id);
