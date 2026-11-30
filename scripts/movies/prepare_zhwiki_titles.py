#!/usr/bin/env python3
"""Read the official zhwiki SQL dumps as data (never execute their SQL)."""
import argparse, collections, csv, gzip, json, pathlib, re, sqlite3
from urllib.parse import quote

HAN = re.compile(r'[\u3400-\u9fff\U00020000-\U0002fa1f]')
QID = re.compile(rb'Q[1-9][0-9]{0,15}$')
PROP = re.compile(rb"^\((\d+),'wikibase_item','(Q[1-9][0-9]{0,15})',[^)]*\)[,;]?$")
PAGE_ID = re.compile(rb'^\((\d+),')
PAGE = re.compile(rb"^\((\d+),(\d+),'((?:[^'\\]|\\.)*)',([01]),")
QUALIFIER = re.compile(r'\s*[（(](?:(?:\d{4}年)?(?:电影|電影|电视剧|電視劇|電視影集|电视系列剧|電視系列劇|動畫|动画|影集|纪录片|紀錄片|电视动画|電視動畫|日本動畫|日本动画)|\d{4} film|film|TV series)[）)]$', re.I)
ESCAPES = {b'0':b'\0',b'n':b'\n',b'r':b'\r',b't':b'\t',b'b':b'\b',b'Z':b'\x1a',b'\\':b'\\',b"'":b"'",b'"':b'"'}

def sql_bytes(v):
    return re.sub(rb'\\(.)',lambda m: ESCAPES.get(m[1],m[1]),v).decode('utf-8','strict')

def props(path, targets):
    out={}
    with gzip.open(path,'rb') as f:
        for raw in f:
            if not raw.startswith(b'(') or b",'wikibase_item'," not in raw:
                continue
            line=raw.strip()
            match=PROP.fullmatch(line)
            if match is None:
                raise ValueError('Unexpected wikibase_item tuple format')
            qid=match[2].decode('ascii')
            if qid in targets:
                pageid=int(match[1])
                if pageid in out and out[pageid]!=qid:
                    raise ValueError('conflicting QIDs for page')
                out[pageid]=qid
    return out

def pages(path, pageids):
    candidates=collections.defaultdict(list)
    for_qid={}
    with gzip.open(path,'rb') as f:
        for raw in f:
            if not raw.startswith(b'('):
                continue
            m=PAGE_ID.match(raw)
            if m is None:
                raise ValueError('Unexpected page tuple format')
            pid=int(m[1])
            qid=pageids.get(pid)
            if qid is None:
                continue
            m=PAGE.match(raw)
            if m is None:
                raise ValueError('Unexpected selected page schema')
            if m[2]!=b'0' or m[4]!=b'0':
                continue
            title=sql_bytes(m[3]).replace('_',' ').strip()
            if not title or len(title)>300 or any(ord(x)<32 for x in title):
                continue
            if not HAN.search(title):
                continue
            display=QUALIFIER.sub('',title).strip()
            if not display or not HAN.search(display):
                display=title
            # Preserve the exact encyclopedia title and never copy article text.
            candidates[qid].append((pid,title,display))
    for qid, rows in candidates.items():
        if len(rows)==1:
            for_qid[qid]=rows[0]
    return for_qid,sum(len(v)>1 for v in candidates.values())

def main():
    p=argparse.ArgumentParser()
    p.add_argument('--root',type=pathlib.Path,required=True)
    p.add_argument('--dump-dir',type=pathlib.Path,required=True)
    p.add_argument('--output',type=pathlib.Path,required=True)
    a=p.parse_args()
    aid=sqlite3.connect((a.root/'aidb.sqlite3').resolve().as_uri()+'?mode=ro',uri=True)
    targets={r[0] for r in aid.execute('SELECT qid FROM works WHERE eligible=1')}
    for line in (a.root/'seed-pilot.jsonl').read_text(encoding='utf-8').splitlines():
        if line.strip():
            targets.add(json.loads(line)['qid'])
    assert all(QID.fullmatch(q.encode('ascii')) for q in targets)
    snapshot='20261101'
    propfile=a.dump_dir/f'zhwiki-{snapshot}-page_props.sql.gz'
    pagefile=a.dump_dir/f'zhwiki-{snapshot}-page.sql.gz'
    by_page=props(propfile,targets)
    print('matched QID page properties',len(by_page),flush=True)
    matched,ambiguous=pages(pagefile,by_page)
    a.output.parent.mkdir(parents=True,exist_ok=True)
    tmp=a.output.with_suffix('.csv.tmp')
    with tmp.open('w',encoding='utf-8',newline='') as f:
        w=csv.writer(f)
        for qid,(pid,title,display) in sorted(matched.items()):
            w.writerow([qid,pid,title,display,'https://zh.wikipedia.org/?curid='+str(pid),'CC BY-SA (Wikimedia)',snapshot])
    tmp.replace(a.output)
    result={'target_qids':len(targets),'matched_page_properties':len(by_page),'unique_chinese_article_titles':len(matched),'ambiguous_qids':ambiguous,'snapshot':snapshot}
    a.output.with_suffix('.manifest.json').write_text(json.dumps(result,ensure_ascii=False,indent=2)+'\n')
    print(json.dumps(result,ensure_ascii=False),flush=True)

if __name__=='__main__':main()
