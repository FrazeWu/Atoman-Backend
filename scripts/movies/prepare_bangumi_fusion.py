#!/usr/bin/env python3
"""Stage source-preserving Bangumi crosswalks; never change canonical work rows."""
import argparse, collections, csv, json, pathlib, re, sqlite3, unicodedata
from build_catalog_crosswalk import identifiers

def norm(s):
    return ''.join(c for c in unicodedata.normalize('NFKC',s or '').casefold() if c.isalnum())
def year(s):
    m=re.match(r'^(\d{4})(?:-|$)',s or '')
    return int(m[1]) if m and 1850<=int(m[1])<=2100 else None
SEASON=re.compile(r'第\s*[0-9一二三四五六七八九十百两〇零]+\s*[季期部]|\bseason\s*[0-9ivx]+\b|\bs[0-9]{1,2}\b|第\s*[0-9一二三四五六七八九十]+\s*シリーズ|\bpart\s*\d+\b|\b(?:ova|oad|ona|special)\b',re.I)
def classify(r):
    imdb,tmdb=identifiers(r['infobox'],r['kind'])
    evidence=[]
    if len(imdb)>1 or len(tmdb)>1:return 'review','multiple_ids'
    if imdb:
        if not r['imdb_id'] or imdb!={r['imdb_id']}:return 'review','imdb_unverified'
        evidence.append('imdb')
    if tmdb:
        if not r['tmdb_id'] or tmdb!={(r['kind'],r['tmdb_id'])}:return 'review','tmdb_unverified'
        evidence.append('tmdb')
    if not evidence:return 'review','no_verified_id'
    y=year(r['release_date']);start=r['year']
    same_title=bool(norm(r['aidb_title'])) and norm(r['aidb_title']) in {norm(r['original_title']),norm(r['chinese_title'])}
    delta=abs(y-start) if y and start else None
    if r['kind']=='movie':
        if r['review_status']!='pending':return 'review','multiple_subjects_for_movie'
        if delta==0 or (delta==1 and (same_title or len(evidence)==2)):
            return 'work_match','+'.join(evidence)+('+year_exact' if delta==0 else '+year_near_corroborated')
        return 'review','movie_date_unconfirmed'
    if not y or not start or y<start-1 or (r['end_year'] and y>r['end_year']+1):
        return 'review','series_date_unconfirmed'
    explicit_season=SEASON.search(' '.join([r['title'] or '',r['original_title'] or '',r['chinese_title'] or '']))
    if r['review_status']=='pending' and r['seasons']==1 and delta==0 and not explicit_season:
        return 'work_match','+'.join(evidence)+'+year_exact+single_season'
    return 'series_reference','+'.join(evidence)+'+subject_not_season_binding'
def main():
    p=argparse.ArgumentParser();p.add_argument('--root',type=pathlib.Path,required=True);p.add_argument('--output',type=pathlib.Path,required=True);a=p.parse_args()
    db=sqlite3.connect((a.root/'crosswalk.sqlite3').resolve().as_uri()+'?mode=ro',uri=True)
    db.row_factory=sqlite3.Row
    for schema,name in [('a','aidb'),('b','bangumi')]:
        db.execute('ATTACH DATABASE ? AS '+schema,((a.root/(name+'.sqlite3')).resolve().as_uri()+'?mode=ro',))
    meta=json.loads(db.execute("SELECT value FROM b.metadata WHERE key='archive'").fetchone()[0])
    assert meta['name']=='dump-2026-11-24.210413Z.zip'
    counts=collections.Counter();details=collections.Counter();chinese=collections.Counter()
    rows=db.execute("""SELECT c.bangumi_id,c.qid,c.kind,c.review_status,
        a.title AS aidb_title,a.year,a.end_year,a.seasons,a.imdb_id,a.tmdb_id,
        b.title,b.original_title,b.chinese_title,b.release_date,b.summary,b.infobox,b.source_url,
        (SELECT count(*) FROM b.episodes e WHERE e.subject_id=b.id AND e.type=0) AS episode_count,
        (SELECT count(*) FROM b.credits e WHERE e.subject_id=b.id) AS credit_count
        FROM candidates c JOIN a.works a ON a.qid=c.qid AND a.eligible=1
        JOIN b.subjects b ON b.id=c.bangumi_id WHERE a.kind=c.kind AND b.kind=c.kind ORDER BY c.bangumi_id""")
    a.output.parent.mkdir(parents=True,exist_ok=True)
    tmp=a.output.with_suffix('.csv.tmp')
    seen=set()
    with tmp.open('w',encoding='utf-8',newline='') as f:
        w=csv.writer(f)
        for r in rows:
            status,reason=classify(r)
            sid=r['bangumi_id']
            assert sid not in seen and sid>0
            assert re.fullmatch(r'Q[1-9][0-9]*',r['qid'])
            seen.add(sid)
            counts[(r['kind'],status)]+=1;details[reason]+=1
            if r['chinese_title']:chinese[status]+=1
            # Data lives in a private source record, not a canonical metadata field.
            w.writerow([sid,r['qid'],r['kind'],status,reason,r['title'] or '',r['original_title'] or '',r['chinese_title'] or '',r['release_date'] or '',r['summary'] or '',r['episode_count'],r['credit_count'],'https://bgm.tv/subject/'+str(sid),'CC BY-SA (per Bangumi copyright statement)',meta['name']])
    assert len(seen)==db.execute('SELECT count(*) FROM candidates').fetchone()[0]
    tmp.replace(a.output)
    report={'rows':len(seen),'by_kind_status':{k+':'+s:n for (k,s),n in sorted(counts.items())},'chinese_titles':dict(chinese),'reasons':dict(details),'conflicts_in_crosswalk':db.execute('SELECT count(*) FROM conflicts').fetchone()[0]}
    a.output.with_suffix('.manifest.json').write_text(json.dumps(report,ensure_ascii=False,indent=2)+'\n')
    print(json.dumps(report,ensure_ascii=False),flush=True)
if __name__=='__main__':main()
