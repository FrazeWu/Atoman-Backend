-- Offline title enrichment, no canonical metadata writes.
DO $guard$
BEGIN
 IF current_database() NOT IN ('atoman_prod','atoman_movies_bulk_qa') THEN RAISE EXCEPTION 'unexpected database'; END IF;
 IF NOT pg_try_advisory_xact_lock(491806129) THEN RAISE EXCEPTION 'catalog import busy'; END IF;
 IF to_regclass('public.movie_zhwiki_titles') IS NOT NULL THEN RAISE EXCEPTION 'title table already exists; refuse first load'; END IF;
 IF to_regclass('public.movie_works') IS NULL OR to_regclass('public.movie_external_work_ids') IS NULL THEN RAISE EXCEPTION 'catalog schema missing'; END IF;
END
$guard$;
SET LOCAL lock_timeout='8s';
SET LOCAL statement_timeout='5min';
CREATE TEMP TABLE incoming_wiki_titles(qid text PRIMARY KEY,page_id bigint UNIQUE NOT NULL,article_title text NOT NULL,display_title text NOT NULL,source_url text NOT NULL,source_license text NOT NULL,snapshot_date text NOT NULL) ON COMMIT DROP;
\copy incoming_wiki_titles FROM 'titles.csv' WITH(FORMAT csv)
CREATE TABLE public.movie_zhwiki_titles(
 work_id uuid PRIMARY KEY, qid text NOT NULL UNIQUE, page_id bigint NOT NULL UNIQUE,
 article_title text NOT NULL, display_title text NOT NULL, source_url text NOT NULL,
 source_license text NOT NULL, snapshot_date text NOT NULL,
 created_at timestamptz, updated_at timestamptz,
 CONSTRAINT fk_movie_zhwiki_titles_work FOREIGN KEY(work_id) REFERENCES public.movie_works(id) ON DELETE RESTRICT,
 CONSTRAINT chk_movie_zhwiki_page CHECK(page_id>0)
);
INSERT INTO public.movie_zhwiki_titles(work_id,qid,page_id,article_title,display_title,source_url,source_license,snapshot_date,created_at,updated_at)
SELECT w.id,i.qid,i.page_id,i.article_title,i.display_title,i.source_url,i.source_license,i.snapshot_date,now(),now()
FROM incoming_wiki_titles i JOIN public.movie_external_work_ids e ON e.provider='wikidata' AND e.namespace='work' AND e.external_id=i.qid AND e.deleted_at IS NULL
JOIN public.movie_works w ON w.id=e.work_id AND w.deleted_at IS NULL AND w.lifecycle_status='active';
DO $verify$
BEGIN
 IF EXISTS(SELECT 1 FROM public.movie_zhwiki_titles WHERE source_url <> 'https://zh.wikipedia.org/?curid='||page_id::text OR source_license <> 'CC BY-SA (Wikimedia)' OR snapshot_date <> '20261101' OR qid !~ '^Q[1-9][0-9]*$' OR btrim(display_title)='' OR length(display_title)>300) THEN RAISE EXCEPTION 'invalid source metadata'; END IF;
 IF (SELECT count(*) FROM public.movie_zhwiki_titles)<>(SELECT count(*) FROM incoming_wiki_titles i JOIN public.movie_external_work_ids e ON e.provider='wikidata' AND e.namespace='work' AND e.external_id=i.qid AND e.deleted_at IS NULL JOIN public.movie_works w ON w.id=e.work_id AND w.lifecycle_status='active' AND w.deleted_at IS NULL) THEN RAISE EXCEPTION 'unexpected title count'; END IF;
END
$verify$;
SELECT count(*) AS zhwiki_titles FROM public.movie_zhwiki_titles;
SELECT count(*) AS missing_production_target FROM incoming_wiki_titles i WHERE NOT EXISTS(SELECT 1 FROM public.movie_zhwiki_titles t WHERE t.qid=i.qid);
