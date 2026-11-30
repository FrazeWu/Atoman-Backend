#!/usr/bin/env python3
"""Match explicit source identifiers only; all Bangumi joins remain review candidates."""
import argparse, collections, pathlib, re, sqlite3

IMDB_FIELD=re.compile(r'^imdb(?:[_ ]?id|链接|编号|编码)?[:：]?$',re.I)
TMDB_FIELD=re.compile(r'^tmdb(?:[_ ]?id)?[:：]?$',re.I)
IMDB=re.compile(r'(?:https?://(?:www\.)?imdb\.com/title/)?(tt[0-9]{7,12})(?:/)?$',re.I)
TMDB_URL=re.compile(r'https?://(?:www\.)?themoviedb\.org/(movie|tv)/([1-9][0-9]{0,15})(?:-[^/?#]*)?/?(?:\?.*)?$')
TMDB_BARE=re.compile(r'([1-9][0-9]{0,15})(?:-[\w.-]+)?$')
def identifiers(infobox,kind):
 imdb=set();tmdb=set()
 for line in (infobox or '').splitlines():
  if '=' not in line or not line.lstrip().startswith('|'):continue
  k,v=line.lstrip()[1:].split('=',1);k=k.strip();v=v.strip()
  if IMDB_FIELD.fullmatch(k):
   m=IMDB.fullmatch(v)
   if m:imdb.add(m[1].lower())
  elif TMDB_FIELD.fullmatch(k):
   m=TMDB_URL.fullmatch(v)
   if m:tmdb.add((m[1],m[2]))
   else:
    m=TMDB_BARE.fullmatch(v)
    if m and kind in ('movie','tv'):tmdb.add((kind,m[1]))
 return imdb,tmdb

def main():
 p=argparse.ArgumentParser();p.add_argument('--root',required=True,type=pathlib.Path);a=p.parse_args()
 aid=sqlite3.connect(a.root/'aidb.sqlite3');bgm=sqlite3.connect(a.root/'bangumi.sqlite3')
 path=a.root/'crosswalk.sqlite3';tmp=path.with_suffix('.sqlite3.build')
 if tmp.exists():raise RuntimeError('inspect previous incomplete build')
 db=sqlite3.connect(tmp)
 db.executescript("""CREATE TABLE candidates(bangumi_id INTEGER NOT NULL,qid TEXT NOT NULL,kind TEXT NOT NULL,reason TEXT NOT NULL,review_status TEXT NOT NULL DEFAULT 'pending',PRIMARY KEY(bangumi_id,qid));CREATE TABLE conflicts(bangumi_id INTEGER PRIMARY KEY,reason TEXT);CREATE INDEX candidate_qid ON candidates(qid);CREATE TABLE metadata(key TEXT PRIMARY KEY,value TEXT);""")
 imdb_map={i:(q,k) for i,q,k in aid.execute("SELECT imdb_id,qid,kind FROM works WHERE eligible=1 AND imdb_id IS NOT NULL")}
 tmdb_map={(k,i):(q,k) for k,i,q in aid.execute("SELECT kind,tmdb_id,qid FROM works WHERE eligible=1 AND tmdb_id IS NOT NULL")}
 counts=collections.Counter()
 for sid,kind,info in bgm.execute('SELECT id,kind,infobox FROM subjects'):
  imdb,tmdb=identifiers(info,kind)
  if len(imdb)>1 or len(tmdb)>1:
   db.execute('INSERT INTO conflicts VALUES(?,?)',(sid,'multiple_explicit_ids'));counts['conflict']+=1;continue
  matches={}
  for v in imdb:
   if v in imdb_map:matches.setdefault(imdb_map[v],[]).append('imdb')
  for v in tmdb:
   if v in tmdb_map:matches.setdefault(tmdb_map[v],[]).append('tmdb')
  if len(matches)>1:
   db.execute('INSERT INTO conflicts VALUES(?,?)',(sid,'external_ids_disagree'));counts['conflict']+=1;continue
  if not matches:continue
  (qid,aidkind),reasons=next(iter(matches.items()))
  if kind not in ('movie','tv') or aidkind!=kind:
   db.execute('INSERT INTO conflicts VALUES(?,?)',(sid,'kind_mismatch_or_unknown'));counts['conflict']+=1;continue
  db.execute('INSERT INTO candidates(bangumi_id,qid,kind,reason) VALUES(?,?,?,?)',(sid,qid,kind,'+'.join(sorted(reasons))))
  counts[kind]+=1
 # A single series can have multiple season subjects; never merge them.
 db.execute("""UPDATE candidates SET review_status='many_subjects' WHERE qid IN (SELECT qid FROM candidates GROUP BY qid HAVING count(*)>1)""")
 db.executemany('INSERT INTO metadata VALUES(?,?)',[('policy','Explicit identifier match only. Review candidates, not auto-merged identities. Keep source licenses separate.'),('aidb','CC0 1.0'),('bangumi','CC BY-SA per official copyright statement')])
 db.commit();assert db.execute('PRAGMA integrity_check').fetchone()[0]=='ok'
 print('crosswalk',dict(counts),'status',db.execute('SELECT kind,review_status,count(*) FROM candidates GROUP BY kind,review_status').fetchall(),flush=True)
 db.close();tmp.replace(path)
if __name__=='__main__':main()
