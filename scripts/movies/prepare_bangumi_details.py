#!/usr/bin/env python3
"""Normalize source episode and personnel metadata; bind only proven single seasons."""
import argparse, collections, csv, datetime, json, pathlib, re, sqlite3, uuid, math
NS=uuid.UUID('74008c04-5689-58d5-8aa1-d32d3e68ff21')
def uid(value):return str(uuid.uuid5(NS,value))
def date(s):
 try:return datetime.date.fromisoformat(s).isoformat() if re.fullmatch(r'\d{4}-\d{2}-\d{2}',s or '') else ''
 except ValueError:return ''
def minutes(s):
 s=(s or '').strip()
 m=re.fullmatch(r'(\d{1,3})\s*m(?:in)?',s,re.I)
 if m:n=int(m[1])
 else:
  m=re.fullmatch(r'(\d{1,2}):([0-5]\d):([0-5]\d)',s)
  if not m:return ''
  n=round(int(m[1])*60+int(m[2])+int(m[3])/60)
 return n if 0<n<=1440 else ''
def safe(s):return (s or '').replace('\x00','').strip()
def role_map(p):
 out={};section=None;code=None
 for line in p.read_text(encoding='utf-8').splitlines():
  m=re.match(r'^    (anime|real): &',line)
  if m:section=m[1];code=None;continue
  if re.match(r'^    \w+:',line):section=None;code=None;continue
  m=re.match(r'^      (\d+):\s*$',line)
  if m:code=int(m[1]);continue
  m=re.match(r'^        cn:\s*"([^"]*)"',line)
  if m and section and code is not None:out[(2 if section=='anime' else 6,code)]=m[1]
 assert out[2,2]=='导演' and out[6,4016]=='主演' and out[6,4003]=='编剧'
 return out
def ids(text):
 # Only explicit structured identity fields, never infer from names.
 out=collections.defaultdict(set)
 for line in (text or '').splitlines():
  if not line.lstrip().startswith('|') or '=' not in line:continue
  k,v=line.lstrip()[1:].split('=',1);k=re.sub(r'[ _-]','',k.strip().lower());v=v.strip()
  for label,keys,pat in [('tmdb',{'tmdb','tmdbid'},r'(?:https?://(?:www\.)?themoviedb\.org/person/)?([1-9]\d{0,15})(?:/)?'),('wikidata',{'wikidata','wikidataid'},r'(?:https?://(?:www\.)?wikidata\.org/wiki/)?(Q[1-9]\d{0,15})(?:/)?'),('imdb',{'imdb','imdbid'},r'(?:https?://(?:www\.)?imdb\.com/name/)?(nm\d{7,12})(?:/)?')]:
   if k in keys:
    m=re.fullmatch(pat,v)
    if m:out[label].add(m[1])
 return {k:next(iter(v)) for k,v in out.items() if len(v)==1},any(len(v)>1 for v in out.values())
def main():
 p=argparse.ArgumentParser();p.add_argument('--root',required=True,type=pathlib.Path);p.add_argument('--roles',required=True,type=pathlib.Path);p.add_argument('--out',required=True,type=pathlib.Path);p.add_argument('--matches',type=pathlib.Path);a=p.parse_args();a.out.mkdir(parents=True,exist_ok=True)
 db=sqlite3.connect((a.root/'aidb.sqlite3').resolve().as_uri()+'?mode=ro',uri=True);db.row_factory=sqlite3.Row
 db.execute('ATTACH DATABASE ? AS b',((a.root/'bangumi.sqlite3').resolve().as_uri()+'?mode=ro',))
 db.execute('CREATE TEMP TABLE m(sid INTEGER PRIMARY KEY,qid TEXT,kind TEXT,status TEXT)')
 with (a.matches or a.root/'fusion-20261130/matches.csv').open(encoding='utf-8',newline='') as f:db.executemany('INSERT INTO m VALUES(?,?,?,?)',((int(r[0]),r[1],r[2],r[3]) for r in csv.reader(f) if r[3] in ('work_match','series_reference')))
 roles=role_map(a.roles);counts=collections.Counter();episodes=[];seasons=[];season_ids={}
 # A single-season designation requires independent agreement on the exact positive integral episode sequence.
 for r in db.execute("""SELECT m.sid,m.qid,a.episodes AS expected,s.release_date FROM m JOIN works a ON a.qid=m.qid AND a.eligible=1 JOIN b.subjects s ON s.id=m.sid WHERE m.kind='tv' AND m.status='work_match' AND a.seasons=1"""):
  ep=db.execute('SELECT id,sort,airdate FROM b.episodes WHERE subject_id=? AND type=0 ORDER BY sort,id',(r['sid'],)).fetchall()
  expected=r['expected']
  if not isinstance(expected,int) or not 1<=expected<=2000 or len(ep)!=expected or [x['sort'] for x in ep]!=list(range(1,expected+1)):
   counts['season_unconfirmed']+=1;continue
  valid=[date(x['airdate']) for x in ep];valid=[v for v in valid if v]
  if valid!=sorted(valid) or (valid and date(r['release_date']) and abs((datetime.date.fromisoformat(valid[0])-datetime.date.fromisoformat(date(r['release_date']))).days)>366):
   counts['season_unconfirmed']+=1;continue
  sid=r['sid'];season_id=uid('bangumi:season:'+str(sid));season_ids[sid]=season_id
  seasons.append([sid,season_id,expected,date(r['release_date'])])
 for r in db.execute("""SELECT e.* FROM m JOIN b.episodes e ON e.subject_id=m.sid ORDER BY e.id"""):
  sort=r['sort'];sid=r['subject_id'];eid=r['id'];typ=r['type']
  if sort is None or not math.isfinite(sort) or abs(sort)>1000000 or typ is None or typ<0:counts['invalid_episode']+=1;continue
  season_id=season_ids.get(sid)
  canonical=uid('bangumi:episode:'+str(eid)) if season_id and typ==0 else ''
  episodes.append([eid,sid,sort,typ,safe(r['title']),safe(r['original_title']),date(r['airdate']),minutes(r['duration']),canonical])
  counts['formal_episode_candidates']+=bool(canonical)
 staff=set();people=set()
 for r in db.execute("""SELECT c.subject_id,c.person_id,c.position,s.type FROM m JOIN b.credits c ON c.subject_id=m.sid JOIN b.subjects s ON s.id=m.sid JOIN b.people p ON p.id=c.person_id"""):
  if r['position'] is None or r['position']<0:counts['invalid_role']+=1;continue
  role=roles.get((r['type'],r['position'])) or '职务 '+str(r['position'])
  staff.add((r['subject_id'],r['person_id'],r['position'],0,role,''));people.add(r['person_id'])
 for r in db.execute("""SELECT c.subject_id,c.person_id,c.character_id,ch.name FROM m JOIN b.voice_credits c ON c.subject_id=m.sid JOIN b.people p ON p.id=c.person_id AND p.type=1 JOIN b.characters ch ON ch.id=c.character_id"""):
  staff.add((r['subject_id'],r['person_id'],-1,r['character_id'],'配音',safe(r['name'])));people.add(r['person_id'])
 persons=[];allowed=set()
 for r in db.execute('SELECT * FROM b.people ORDER BY id'):
  if r['id'] not in people or r['type'] not in (1,2,3) or not safe(r['name']):continue
  identity,ambiguous=ids(r['infobox']) if r['type']==1 else ({},False)
  persons.append([r['id'],safe(r['name']),r['type'],identity.get('wikidata','') if not ambiguous else '',identity.get('tmdb','') if not ambiguous else '',identity.get('imdb','') if not ambiguous else '']);allowed.add(r['id'])
 staff=sorted(x for x in staff if x[1] in allowed)
 def output(name,rows):
  with (a.out/(name+'.csv')).open('w',encoding='utf-8',newline='') as f:csv.writer(f).writerows(rows)
 output('seasons',seasons);output('episodes',episodes);output('people',persons);output('credits',staff)
 report=dict(counts,season_candidates=len(seasons),source_episodes=len(episodes),source_people=len(persons),source_credits=len(staff),staff_credits=sum(r[2]>=0 for r in staff),voice_credits=sum(r[2]==-1 for r in staff))
 (a.out/'manifest.json').write_text(json.dumps(report,ensure_ascii=False,indent=2)+'\n');print(json.dumps(report,ensure_ascii=False),flush=True)
if __name__=='__main__':main()
