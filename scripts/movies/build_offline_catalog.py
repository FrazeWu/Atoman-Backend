#!/usr/bin/env python3
"""Build independent, rebuildable SQLite catalogs from downloaded archives.
No network, production access, or external ratings. Preserve distinct licenses.
"""
import argparse, collections, csv, datetime, hashlib, json, pathlib, re, sqlite3, zipfile

FILM_FILES = ['films-before-1950'] + [f'films-{y}s' for y in range(1950,2030,10)]
QID = re.compile(r'Q[1-9][0-9]{0,15}$')
IMDB = re.compile(r'tt[0-9]{7,12}$')
TMDB = re.compile(r'[1-9][0-9]{0,15}$')
HAN = re.compile(r'[\u3400-\u9fff]')
CC0='CC0 1.0'
BYSA='CC BY-SA (per Bangumi copyright statement)'
COUNTRY = {
 'United States':'US','United Kingdom':'GB','France':'FR','Germany':'DE','Italy':'IT',
 'Japan':'JP','Canada':'CA','Australia':'AU','South Korea':'KR','Spain':'ES',
 'Mexico':'MX','Philippines':'PH','Hong Kong':'HK',"People's Republic of China":'CN',
 'China':'CN','Taiwan':'TW','Republic of China':'TW', 'India':'IN','Sweden':'SE',
 'Argentina':'AR','Brazil':'BR','Netherlands':'NL','Belgium':'BE','Russia':'RU',
 'Denmark':'DK','Poland':'PL','Austria':'AT','Norway':'NO','Pakistan':'PK','Ireland':'IE',
 'Turkey':'TR','Hungary':'HU','Finland':'FI','Portugal':'PT','Greece':'GR','Thailand':'TH',
 'Indonesia':'ID','Malaysia':'MY','Singapore':'SG','Vietnam':'VN','New Zealand':'NZ',
 'Switzerland':'CH','Czech Republic':'CZ','Czechia':'CZ','Romania':'RO','Ukraine':'UA',
 'Israel':'IL','Iran':'IR','Egypt':'EG','South Africa':'ZA','Chile':'CL','Colombia':'CO',
 'Iceland':'IS','Luxembourg':'LU','Bulgaria':'BG','Croatia':'HR','Serbia':'RS',
 'Slovakia':'SK','Slovenia':'SI','Estonia':'EE','Latvia':'LV','Lithuania':'LT','Peru':'PE',
 'North Korea':'KP','Bangladesh':'BD','Nepal':'NP','Sri Lanka':'LK',
}
GENRE = {
 'drama':'drama','comedy':'comedy','action':'action','documentary':'documentary',
 'documentary television program':'documentary','romance':'romance','crime':'crime',
 'thriller':'thriller','horror':'horror','adventure':'adventure','musical':'music',
 'science fiction':'science_fiction','fantasy':'fantasy','western':'western',
 'reality television':'reality','war':'war','mystery':'mystery','historical':'history',
 'family':'family','animation':'animation','animated':'animation','animated film':'animation',
 'anime':'animation','animated television series':'animation','live-action/animated':'animation',
 'talk show':'talk','sitcom':'comedy','comedy drama':'drama','romantic comedy':'comedy',
 'action-adventure':'adventure','biographical':'biographical','silent':'silent',
 'soap opera':'soap','game show':'reality','martial arts':'action',"children's":'family',
}
def sha(path):
 h=hashlib.sha256()
 with path.open('rb') as f:
  for c in iter(lambda:f.read(4<<20),b''):h.update(c)
 return h.hexdigest()
def j(v):return json.dumps(v,ensure_ascii=False,separators=(',',':'))
def parts(v):return list(dict.fromkeys(s.strip() for s in (v or '').split(';') if s.strip()))
def number(v,lo=0,hi=1000000):
 try:
  n=int(v)
  return n if lo<=n<=hi else None
 except (TypeError,ValueError):return None
def open_build(path):
 tmp=path.with_suffix('.sqlite3.build')
 if tmp.exists():raise RuntimeError(f'previous incomplete build exists: {tmp}; inspect before retry')
 db=sqlite3.connect(tmp)
 db.execute('PRAGMA journal_mode=OFF')
 db.execute('PRAGMA synchronous=OFF')
 db.execute('PRAGMA temp_store=MEMORY')
 db.execute('CREATE TABLE metadata(key TEXT PRIMARY KEY,value TEXT NOT NULL)')
 return db,tmp
def finish(db,tmp,path):
 db.commit()
 assert db.execute('PRAGMA integrity_check').fetchone()[0]=='ok'
 db.close()
 tmp.replace(path)
 print('verified database',path,'bytes',path.stat().st_size,flush=True)

def build_aidb(root):
 path=root/'aidb.sqlite3';db,tmp=open_build(path)
 db.executescript("""
 CREATE TABLE works(
  row_id INTEGER PRIMARY KEY, dataset TEXT NOT NULL, qid TEXT NOT NULL, kind TEXT NOT NULL,
  title TEXT NOT NULL, year INTEGER, end_year INTEGER, directors TEXT, creators TEXT,
  countries TEXT NOT NULL, language TEXT, runtime_minutes INTEGER, genres TEXT NOT NULL,
  network TEXT, seasons INTEGER, episodes INTEGER, imdb_id TEXT, tmdb_id TEXT,
  country_codes TEXT NOT NULL, genre_codes TEXT NOT NULL, source_url TEXT NOT NULL,
  eligible INTEGER NOT NULL DEFAULT 1, reason TEXT NOT NULL DEFAULT '');
 CREATE INDEX works_qid ON works(qid);
 CREATE INDEX works_imdb ON works(imdb_id);
 CREATE INDEX works_tmdb ON works(kind,tmdb_id);
 """)
 manifest=[]
 for name in FILM_FILES+['tv-series']:
  p=root/'aidb'/(name+'.csv')
  kind='tv' if name=='tv-series' else 'movie'
  batch=[]
  with p.open(encoding='utf-8-sig',newline='') as f:
   r=csv.DictReader(f)
   for x in r:
    q=x['entity'].strip();title=x['title'].strip();imdb=x['imdb_id'].strip();tmdb=x['tmdb_id'].strip()
    countries=parts(x.get('countries'));genres=parts(x.get('genres'))
    reason=''
    if not QID.fullmatch(q) or not title or len(title)>300:reason='invalid_work'
    if imdb and not IMDB.fullmatch(imdb):reason='invalid_imdb'
    if tmdb and not TMDB.fullmatch(tmdb):reason='invalid_tmdb'
    batch.append((name,q,kind,title,number(x.get('year') or x.get('start_year'),1850,2100),
      number(x.get('end_year'),1850,2100),x.get('directors',''),x.get('creators',''),
      j(countries),x.get('language',''),number(x.get('runtime_min'),1,1440),j(genres),
      x.get('network',''),number(x.get('seasons')),number(x.get('episodes')),
      imdb or None,tmdb or None,j(sorted({COUNTRY[c] for c in countries if c in COUNTRY})),
      j(sorted({GENRE[g.lower()] for g in genres if g.lower() in GENRE})),
      'https://aidb.si/d/'+name,0 if reason else 1,reason))
  db.executemany('INSERT INTO works(dataset,qid,kind,title,year,end_year,directors,creators,countries,language,runtime_minutes,genres,network,seasons,episodes,imdb_id,tmdb_id,country_codes,genre_codes,source_url,eligible,reason) VALUES('+','.join('?' for _ in range(22))+')',batch)
  manifest.append({'file':p.name,'sha256':sha(p),'rows':len(batch)})
  print('AIDb staged',name,len(batch),flush=True)
 # Conflicts are quarantined, not resolved by fuzzy titles.
 db.execute("UPDATE works SET eligible=0,reason='qid_conflict' WHERE qid IN (SELECT qid FROM works GROUP BY qid HAVING COUNT(*)>1)")
 db.execute("UPDATE works SET eligible=0,reason='imdb_conflict' WHERE imdb_id IN (SELECT imdb_id FROM works WHERE imdb_id IS NOT NULL GROUP BY imdb_id HAVING COUNT(DISTINCT qid)>1)")
 db.execute("UPDATE works SET eligible=0,reason='tmdb_conflict' WHERE EXISTS(SELECT 1 FROM (SELECT kind,tmdb_id FROM works WHERE tmdb_id IS NOT NULL GROUP BY kind,tmdb_id HAVING COUNT(DISTINCT qid)>1) dup WHERE dup.kind=works.kind AND dup.tmdb_id=works.tmdb_id)")
 db.executescript("CREATE INDEX works_title ON works(title COLLATE NOCASE); CREATE INDEX works_eligible_kind_year ON works(eligible,kind,year);")
 db.executemany('INSERT INTO metadata VALUES(?,?)',[('license',CC0),('attribution','Data from Wikidata (CC0), compiled by its volunteer editors from cited sources; via AIDb (https://aidb.si/c/entertainment)'),('manifest',j(manifest))])
 print('AIDb counts',db.execute('SELECT kind,eligible,count(*) FROM works GROUP BY kind,eligible').fetchall(),flush=True)
 print('AIDb conflicts',db.execute("SELECT reason,count(*) FROM works WHERE eligible=0 GROUP BY reason").fetchall(),flush=True)
 finish(db,tmp,path)

def build_bangumi(root):
 path=root/'bangumi.sqlite3';db,tmp=open_build(path)
 meta=json.loads((root/'bangumi/latest.json').read_text())
 archive=root/'bangumi'/meta['name']
 assert archive.stat().st_size==meta['size'] and 'sha256:'+sha(archive)==meta['digest']
 z=zipfile.ZipFile(archive)
 db.executescript("""
 CREATE TABLE subjects(id INTEGER PRIMARY KEY,type INTEGER,platform INTEGER,kind TEXT,title TEXT,original_title TEXT,chinese_title TEXT,release_date TEXT,summary TEXT,infobox TEXT,meta_tags TEXT,source_url TEXT);
 CREATE TABLE episodes(id INTEGER PRIMARY KEY,subject_id INTEGER NOT NULL,sort REAL,type INTEGER,title TEXT,original_title TEXT,airdate TEXT,duration TEXT);
 CREATE TABLE people(id INTEGER PRIMARY KEY,name TEXT,type INTEGER,career TEXT,infobox TEXT);
 CREATE TABLE credits(subject_id INTEGER NOT NULL,person_id INTEGER NOT NULL,position INTEGER,appear_eps TEXT);
 CREATE TABLE relations(subject_id INTEGER NOT NULL,related_subject_id INTEGER NOT NULL,relation_type INTEGER,sort INTEGER);
 CREATE TABLE characters(id INTEGER PRIMARY KEY,name TEXT,role INTEGER);
 CREATE TABLE subject_characters(subject_id INTEGER,character_id INTEGER,type INTEGER,sort INTEGER);
 CREATE TABLE voice_credits(subject_id INTEGER,person_id INTEGER,character_id INTEGER,type INTEGER);
 """)
 subjects=set(); people=set(); characters=set();batch=[]
 anime={1:'tv',2:'tv',3:'movie',4:'movie',5:'tv',2006:'tv'}
 real={1:'tv',2:'tv',3:'tv',6001:'tv',6002:'movie',6003:'other',6004:'tv'}
 def insert(sql,rows):
  if rows:db.executemany(sql,rows)
 def stream(name):
  with z.open(name+'.jsonlines') as f:
   for line in f:yield json.loads(line)
 for r in stream('subject'):
  t=r.get('type'); p=r.get('platform')
  if t not in (2,6) or r.get('nsfw') is not False:continue
  title=(r.get('name_cn') or r.get('name') or '').strip()
  if not title:continue
  sid=r['id'];subjects.add(sid)
  kind=(anime if t==2 else real).get(p,'unclassified')
  batch.append((sid,t,p,kind,title,r.get('name',''),r.get('name_cn',''),r.get('date',''),r.get('summary',''),r.get('infobox',''),j(r.get('meta_tags',[])),'https://bgm.tv/subject/'+str(sid)))
  if len(batch)>=2000:insert('INSERT INTO subjects VALUES(?,?,?,?,?,?,?,?,?,?,?,?)',batch);batch=[]
 insert('INSERT INTO subjects VALUES(?,?,?,?,?,?,?,?,?,?,?,?)',batch)
 print('Bangumi subjects',len(subjects),flush=True)
 batch=[]
 for r in stream('episode'):
  if r.get('subject_id') not in subjects:continue
  batch.append((r['id'],r['subject_id'],r.get('sort'),r.get('type'),r.get('name_cn') or r.get('name',''),r.get('name',''),r.get('airdate',''),str(r.get('duration',''))))
  if len(batch)>=5000:insert('INSERT INTO episodes VALUES(?,?,?,?,?,?,?,?)',batch);batch=[]
 insert('INSERT INTO episodes VALUES(?,?,?,?,?,?,?,?)',batch)
 print('Bangumi episodes',db.execute('SELECT count(*) FROM episodes').fetchone()[0],flush=True)
 batch=[]
 for r in stream('subject-persons'):
  if r.get('subject_id') not in subjects:continue
  people.add(r['person_id']);batch.append((r['subject_id'],r['person_id'],r.get('position'),r.get('appear_eps','')))
  if len(batch)>=10000:insert('INSERT INTO credits VALUES(?,?,?,?)',batch);batch=[]
 insert('INSERT INTO credits VALUES(?,?,?,?)',batch)
 batch=[]
 for r in stream('person-characters'):
  if r.get('subject_id') not in subjects:continue
  people.add(r['person_id']);characters.add(r['character_id']);batch.append((r['subject_id'],r['person_id'],r['character_id'],r.get('type')))
  if len(batch)>=10000:insert('INSERT INTO voice_credits VALUES(?,?,?,?)',batch);batch=[]
 insert('INSERT INTO voice_credits VALUES(?,?,?,?)',batch)
 batch=[]
 for r in stream('subject-characters'):
  if r.get('subject_id') not in subjects:continue
  characters.add(r['character_id']);batch.append((r['subject_id'],r['character_id'],r.get('type'),r.get('order')))
  if len(batch)>=10000:insert('INSERT INTO subject_characters VALUES(?,?,?,?)',batch);batch=[]
 insert('INSERT INTO subject_characters VALUES(?,?,?,?)',batch)
 batch=[]
 for r in stream('person'):
  if r['id'] not in people:continue
  batch.append((r['id'],r.get('name',''),r.get('type'),j(r.get('career',[])),r.get('infobox','')))
  if len(batch)>=3000:insert('INSERT INTO people VALUES(?,?,?,?,?)',batch);batch=[]
 insert('INSERT INTO people VALUES(?,?,?,?,?)',batch)
 batch=[]
 for r in stream('character'):
  if r['id'] not in characters:continue
  batch.append((r['id'],r.get('name',''),r.get('role')))
  if len(batch)>=5000:insert('INSERT INTO characters VALUES(?,?,?)',batch);batch=[]
 insert('INSERT INTO characters VALUES(?,?,?)',batch)
 batch=[]
 for r in stream('subject-relations'):
  if r.get('subject_id') not in subjects or r.get('related_subject_id') not in subjects:continue
  batch.append((r['subject_id'],r['related_subject_id'],r.get('relation_type'),r.get('order')))
  if len(batch)>=10000:insert('INSERT INTO relations VALUES(?,?,?,?)',batch);batch=[]
 insert('INSERT INTO relations VALUES(?,?,?,?)',batch)
 # Orphan relations are not eligible for use.
 db.executescript("""
 DELETE FROM credits WHERE person_id NOT IN (SELECT id FROM people);
 DELETE FROM voice_credits WHERE person_id NOT IN (SELECT id FROM people) OR character_id NOT IN (SELECT id FROM characters);
 DELETE FROM subject_characters WHERE character_id NOT IN (SELECT id FROM characters);
 CREATE INDEX subject_title ON subjects(title COLLATE NOCASE);
 CREATE INDEX subject_original ON subjects(original_title COLLATE NOCASE);
 CREATE INDEX subject_kind ON subjects(kind);
 CREATE INDEX episode_work ON episodes(subject_id,sort);
 CREATE INDEX credit_work ON credits(subject_id);
 CREATE INDEX credit_person ON credits(person_id);
 CREATE INDEX relation_work ON relations(subject_id);
 CREATE INDEX voice_work ON voice_credits(subject_id);
 CREATE INDEX subject_character_work ON subject_characters(subject_id);
 """)
 db.executemany('INSERT INTO metadata VALUES(?,?)',[('license',BYSA),('attribution','Bangumi volunteer contributors; https://bangumi.tv/about/copyright'),('archive',j(meta)),('publication','local reference only; preserve source-level share-alike, review season mapping and embedded third-party text before publication')])
 print('Bangumi counts',db.execute("SELECT type,kind,count(*),sum(chinese_title<>'') FROM subjects GROUP BY type,kind").fetchall(),flush=True)
 for t in ['episodes','people','credits','relations','characters','subject_characters','voice_credits']:print(t,db.execute('SELECT count(*) FROM '+t).fetchone()[0],flush=True)
 finish(db,tmp,path)
def main():
 p=argparse.ArgumentParser();p.add_argument('--root',type=pathlib.Path,required=True);p.add_argument('--source',choices=['aidb','bangumi'],required=True);a=p.parse_args()
 (build_aidb if a.source=='aidb' else build_bangumi)(a.root)
if __name__=='__main__':main()
