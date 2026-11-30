#!/usr/bin/env python3
"""Export only eligible CC0 rows for the existing idempotent Go importer."""
import argparse, json, pathlib, re, sqlite3

def main():
 p=argparse.ArgumentParser()
 p.add_argument('--db',type=pathlib.Path,required=True)
 p.add_argument('--output',type=pathlib.Path,required=True)
 p.add_argument('--kind',choices=['all','movie','tv'],default='all')
 p.add_argument('--limit',type=int,default=500)
 p.add_argument('--offset',type=int,default=0)
 p.add_argument('--qid',help='exact Wikidata entity ID')
 p.add_argument('--query',help='literal title substring')
 p.add_argument('--year-min',type=int,default=1850)
 p.add_argument('--year-max',type=int,default=2100)
 a=p.parse_args()
 if not 1<=a.limit<=50000 or a.offset<0 or a.year_min>a.year_max:p.error('invalid range')
 db=sqlite3.connect(a.db.resolve().as_uri()+'?mode=ro',uri=True)
 db.row_factory=sqlite3.Row
 assert db.execute("SELECT value FROM metadata WHERE key='license'").fetchone()[0]=='CC0 1.0'
 # Deterministic catalogue order; not a popularity or external-rating ranking.
 q="""SELECT * FROM works WHERE eligible=1 AND (year IS NULL OR year BETWEEN ? AND ?)"""
 args=[a.year_min,a.year_max]
 if a.kind!='all':q+=' AND kind=?';args.append(a.kind)
 if a.qid:
  if not re.fullmatch(r'Q[1-9][0-9]{0,15}',a.qid):p.error('invalid QID')
  q+=' AND qid=?';args.append(a.qid)
 if a.query:
  q+=' AND instr(lower(title),lower(?))>0';args.append(a.query)
 q+=' ORDER BY year DESC NULLS LAST, CAST(substr(qid,2) AS INTEGER), row_id LIMIT ? OFFSET ?';args.extend([a.limit,a.offset])
 rows=db.execute(q,args)
 tmp=a.output.with_suffix(a.output.suffix+'.tmp')
 n=0
 with tmp.open('w',encoding='utf-8') as f:
  for r in rows:
   seed={'qid':r['qid'],'dataset':r['dataset'],'kind':r['kind'],'title':r['title'],
         'release_year':r['year'],'runtime_minutes':r['runtime_minutes'],
         'genres':json.loads(r['genre_codes']),'countries':json.loads(r['country_codes']),
         'imdb_id':r['imdb_id'] or '', 'tmdb_id':r['tmdb_id'] or '', 'people':[], 'aliases':[]}
   f.write(json.dumps(seed,ensure_ascii=False,separators=(',',':'))+'\n');n+=1
 if not n:tmp.unlink();raise RuntimeError('no eligible records')
 tmp.replace(a.output)
 print('exported',n,a.output)
if __name__=='__main__':main()
