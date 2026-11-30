-- Execute exclusively as a single transaction with ON_ERROR_STOP.
-- Only for an empty first-load movie namespace; never overwrite existing catalog.
DO $gate$
BEGIN
 IF current_database() NOT IN ('atoman_prod','atoman_movies_bulk_qa') THEN
   RAISE EXCEPTION 'Unexpected database';
 END IF;
 IF NOT pg_try_advisory_xact_lock(491806129) THEN RAISE EXCEPTION 'Import lock busy'; END IF;
 IF EXISTS (SELECT 1 FROM pg_tables WHERE schemaname='public' AND tablename LIKE 'movie_%') THEN
   RAISE EXCEPTION 'Movie tables already exist; refuse first-load migration';
 END IF;
 IF EXISTS (SELECT 1 FROM public.revisions WHERE content_type IN ('movie_work','movie_season')) THEN RAISE EXCEPTION 'Movie revisions already exist'; END IF;
 IF (SELECT count(*) FROM public."Users" WHERE role='owner' AND is_active AND deleted_at IS NULL)<>1 THEN RAISE EXCEPTION 'Expected exactly one active owner'; END IF;
END
$gate$;
\ir movie-schema-clean.sql
SET LOCAL lock_timeout='10s';
SET LOCAL statement_timeout='10min';
CREATE TEMP TABLE import_works(id uuid PRIMARY KEY,kind text,title text,original_title text,release_year bigint,release_date text,runtime_minutes bigint,genres jsonb,countries jsonb,source text,snapshot jsonb) ON COMMIT DROP;
CREATE TEMP TABLE import_sources(work_id uuid,provider text,namespace text,external_id text,source_url text,PRIMARY KEY(provider,namespace,external_id)) ON COMMIT DROP;
CREATE TEMP TABLE import_categories(work_id uuid,category text,PRIMARY KEY(work_id,category)) ON COMMIT DROP;
CREATE TEMP TABLE import_aliases(work_id uuid,title text,PRIMARY KEY(work_id,title)) ON COMMIT DROP;
CREATE TEMP TABLE import_people(id uuid PRIMARY KEY,name text) ON COMMIT DROP;
CREATE TEMP TABLE import_person_sources(person_id uuid,provider text,external_id text,PRIMARY KEY(provider,external_id)) ON COMMIT DROP;
CREATE TEMP TABLE import_credits(work_id uuid,person_id uuid,role text,PRIMARY KEY(work_id,person_id,role)) ON COMMIT DROP;
\copy import_works FROM 'load/works.csv' WITH (FORMAT csv)
\copy import_sources FROM 'load/sources.csv' WITH (FORMAT csv)
\copy import_categories FROM 'load/categories.csv' WITH (FORMAT csv)
\copy import_aliases FROM 'load/aliases.csv' WITH (FORMAT csv)
\copy import_people FROM 'load/people.csv' WITH (FORMAT csv)
\copy import_person_sources FROM 'load/person_sources.csv' WITH (FORMAT csv)
\copy import_credits FROM 'load/credits.csv' WITH (FORMAT csv)
INSERT INTO public.movie_works(id,created_at,updated_at,kind,title,original_title,description,release_year,release_date,runtime_minutes,original_language,genres,countries,poster_url,lifecycle_status)
SELECT id,now(),now(),kind,title,coalesce(original_title,''),'',release_year,coalesce(release_date,''),runtime_minutes,'',genres,countries,'','active' FROM import_works;
INSERT INTO public.movie_external_work_ids(id,created_at,updated_at,work_id,provider,namespace,external_id,source_url)
SELECT gen_random_uuid(),now(),now(),work_id,provider,namespace,external_id,source_url FROM import_sources;
INSERT INTO public.movie_categories(id,created_at,updated_at,work_id,category)
SELECT gen_random_uuid(),now(),now(),work_id,category FROM import_categories;
INSERT INTO public.movie_aliases(id,created_at,updated_at,work_id,title)
SELECT gen_random_uuid(),now(),now(),work_id,title FROM import_aliases;
INSERT INTO public.movie_people(id,created_at,updated_at,name,original_name,biography,portrait_url,lifecycle_status)
SELECT id,now(),now(),name,'','','','active' FROM import_people;
INSERT INTO public.movie_person_external_ids(id,created_at,updated_at,person_id,provider,external_id)
SELECT gen_random_uuid(),now(),now(),person_id,provider,external_id FROM import_person_sources;
INSERT INTO public.movie_credits(id,created_at,updated_at,work_id,person_id,role,"character",display_order)
SELECT gen_random_uuid(),now(),now(),work_id,person_id,role,'',row_number() OVER(PARTITION BY work_id ORDER BY role,person_id) FROM import_credits;
INSERT INTO public.revisions(id,created_at,updated_at,content_type,content_id,version_number,content_snapshot,editor_id,edit_summary,edit_type,status,reviewer_id,reviewed_at,review_notes,is_current)
SELECT gen_random_uuid(),now(),now(),'movie_work',w.id,1,w.snapshot,u.uuid,w.source,'creation','approved',u.uuid,now(),'Authorized initial offline catalog import; automated source provenance, not a manual editorial review.',true
FROM import_works w CROSS JOIN (SELECT uuid FROM public."Users" WHERE role='owner' AND is_active AND deleted_at IS NULL) u;
DO $verify$
BEGIN
 IF (SELECT count(*) FROM public.movie_works)<>(SELECT count(*) FROM import_works) THEN RAISE EXCEPTION 'Work count mismatch'; END IF;
 IF (SELECT count(*) FROM public.movie_external_work_ids)<>(SELECT count(*) FROM import_sources) THEN RAISE EXCEPTION 'Source count mismatch'; END IF;
 IF (SELECT count(*) FROM public.movie_credits)<>(SELECT count(*) FROM import_credits) THEN RAISE EXCEPTION 'Credit count mismatch'; END IF;
 IF (SELECT count(*) FROM public.revisions WHERE content_type='movie_work' AND is_current)<>(SELECT count(*) FROM import_works) THEN RAISE EXCEPTION 'Revision count mismatch'; END IF;
 IF EXISTS (SELECT 1 FROM public.movie_ratings) THEN RAISE EXCEPTION 'Unexpected external ratings'; END IF;
END
$verify$;
SELECT kind,count(*) FROM public.movie_works GROUP BY kind ORDER BY kind;
SELECT count(*) AS source_ids FROM public.movie_external_work_ids;
SELECT count(*) AS people FROM public.movie_people;
SELECT count(*) AS credits FROM public.movie_credits;
SELECT count(*) AS ratings FROM public.movie_ratings;
