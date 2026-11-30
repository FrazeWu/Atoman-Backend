#!/usr/bin/env python3
"""Prepare an append-only first catalog load from a validated AIDb SQLite snapshot."""
import argparse,csv,json,pathlib,sqlite3,uuid,re,collections

NS=uuid.UUID('74008c04-5689-58d5-8aa1-d32d3e68ff21')
def uid(s):return str(uuid.uuid5(NS,s))
def j(v):return json.dumps(v,ensure_ascii=False,separators=(',',':'))
def write(path,rows):
 with path.open('w',encoding='utf-8',newline='') as f:
  w=csv.writer(f);w.writerows(rows)
def main():
 p=argparse.ArgumentParser();p.add_argument('--root',type=pathlib.Path,required=True);p.add_argument('--pilot',type=pathlib.Path,required=True);p.add_argument('--out',type=pathlib.Path,required=True);p.add_argument('--limit',type=int);a=p.parse_args()
 a.out.mkdir(parents=True,exist_ok=True)
 c=sqlite3.connect(a.root/'aidb.sqlite3');c.row_factory=sqlite3.Row
 assert c.execute('PRAGMA integrity_check').fetchone()[0]=='ok'
 assert c.execute("SELECT value FROM metadata WHERE key='license'").fetchone()[0]=='CC0 1.0'
 pilot={x['qid']:x for x in map(json.loads,a.pilot.read_text().splitlines())}
 all_rows={};aliases=[];people={};person_refs={};credits=set();counts=collections.Counter()
 pi_imdb={x['imdb_id']:q for q,x in pilot.items() if x.get('imdb_id')}
 pi_tmdb={(x['kind'],x['tmdb_id']):q for q,x in pilot.items() if x.get('tmdb_id')}
 query="SELECT * FROM works WHERE eligible=1 ORDER BY row_id"
 for r in c.execute(query):
  q=r['qid'];kind=r['kind'];gs=json.loads(r['genres'])
  if any(re.search(r'\bpornograph|\badult film\b|\bsexploitation\b|^adult$',g,re.I) for g in gs):
   counts['withheld_explicit_adult_genre']+=1;continue
  if (r['imdb_id'] and pi_imdb.get(r['imdb_id'],q)!=q) or (r['tmdb_id'] and pi_tmdb.get((kind,r['tmdb_id']),q)!=q):
   counts['withheld_pilot_id_conflict']+=1;continue
  if q in pilot:
   x=pilot[q]
   if x['kind']!=kind or any(x.get(k) and r[k] and x[k]!=r[k] for k in ('imdb_id','tmdb_id')):
    counts['withheld_pilot_id_conflict']+=1;continue
  elif a.limit is not None and len(all_rows)>=a.limit:continue
  all_rows[q]={'qid':q,'dataset':r['dataset'],'kind':kind,'title':r['title'],'original_title':'','release_year':r['year'],'release_date':'','runtime_minutes':r['runtime_minutes'],'genres':json.loads(r['genre_codes']),'countries':json.loads(r['country_codes']),'imdb_id':r['imdb_id'] or '','tmdb_id':r['tmdb_id'] or ''}
 for q,r in pilot.items():
  base=all_rows.get(q,{})
  dataset=base.get('dataset','')
  base.update({k:v for k,v in r.items() if v is not None and v!='' and v!=[]})
  base['dataset']=dataset
  all_rows[q]=base
 workrows=[];source_rows=[];category_rows=[];seen_id={}
 for q,r in all_rows.items():
  wid=uid('work:'+q);kind=r['kind'];source='https://www.wikidata.org/wiki/'+q;dataset=r.get('dataset','')
  summary=source+(' (via https://aidb.si/d/'+dataset+')' if dataset else '')
  snapshot=j({'title':r['title'],'original_title':r.get('original_title',''),'description':'','release_date':r.get('release_date',''),'source':summary})
  workrows.append([wid,r['kind'],r['title'],r.get('original_title',''),r.get('release_year'),r.get('release_date',''),r.get('runtime_minutes'),j(r.get('genres') or []),j(r.get('countries') or []),summary,snapshot])
  source_ids=[('wikidata','work',q,source),('imdb','work',r.get('imdb_id',''),source),('wikidata_tmdb',kind,r.get('tmdb_id',''),source)]
  if dataset:source_ids.append(('aidb',dataset,q,'https://aidb.si/d/'+dataset))
  for provider,namespace,ext,url in source_ids:
   if not ext:continue
   key=(provider,namespace,ext);assert key not in seen_id or seen_id[key]==wid,('ID conflict',key)
   seen_id[key]=wid;source_rows.append([wid,provider,namespace,ext,url])
  cats={'movie' if kind=='movie' else 'series'}
  for g in r.get('genres',[]):
   if g in ('animation','documentary'):cats.add(g)
   if g in ('reality','talk'):cats.add('variety')
  category_rows.extend([wid,cat] for cat in sorted(cats))
  aliases.extend([wid,t] for t in sorted(set(r.get('aliases',[]))-{r['title'],r.get('original_title',''),''}))
  for order,person in enumerate(r.get('people',[])):
   pid=uid('person:'+person['qid']);people.setdefault(pid,person['name'])
   for typ,ext in [('wikidata',person['qid']),('tmdb',person['tmdb_id'])]:
    k=(typ,ext);assert k not in person_refs or person_refs[k]==pid;person_refs[k]=pid
   credits.add((wid,pid,person['role']))
  counts[kind]+=1
 assert len(workrows)==len({r[0] for r in workrows})
 write(a.out/'works.csv',workrows);write(a.out/'sources.csv',source_rows);write(a.out/'categories.csv',category_rows);write(a.out/'aliases.csv',aliases)
 write(a.out/'people.csv',sorted(people.items()));write(a.out/'person_sources.csv',[(pid,typ,ext) for (typ,ext),pid in sorted(person_refs.items())]);write(a.out/'credits.csv',sorted(credits))
 report=dict(counts,works=len(workrows),source_ids=len(source_rows),categories=len(category_rows),aliases=len(aliases),people=len(people),credits=len(credits),external_ratings=0)
 (a.out/'manifest.json').write_text(json.dumps(report,ensure_ascii=False,indent=2)+'\n')
 print(json.dumps(report,ensure_ascii=False),flush=True)
if __name__=='__main__':main()
