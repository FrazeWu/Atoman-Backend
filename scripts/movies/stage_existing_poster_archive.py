#!/usr/bin/env python3
"""Mirror previously verified public-domain poster image files, without metadata API calls."""
import argparse, hashlib, json, pathlib, re, threading, urllib.parse
from concurrent.futures import ThreadPoolExecutor
import requests

MAX_SIZE=5*1024*1024
QID=re.compile(r'Q[1-9][0-9]*')
PD={'public domain','cc0','cc0 1.0'}

def main():
    p=argparse.ArgumentParser()
    p.add_argument('--verified-manifest',required=True,type=pathlib.Path)
    p.add_argument('--out',required=True,type=pathlib.Path)
    p.add_argument('--limit',type=int,default=100)
    a=p.parse_args()
    assert 1<=a.limit<=1000
    rows=json.loads(a.verified_manifest.read_text(encoding='utf-8'))
    assert isinstance(rows,list) and len({x['qid'] for x in rows})==len(rows)
    a.out.mkdir(parents=True,exist_ok=True)
    manifest=a.out/'manifest.json'
    stop=threading.Event()
    old=json.loads(manifest.read_text()) if manifest.exists() else []
    completed={r['qid']:r for r in old}
    index={x['qid']:x for x in rows}
    for q,r in completed.items():
        assert q in index and QID.fullmatch(q) and pathlib.Path(r['file']).name==r['file']
        assert r['previous_url']==index[q]['poster_url'] and r['source_id']==str(index[q]['page_id'])
        assert r['license']==index[q]['license'] and r['source_url']==index[q]['source_url']
        f=a.out/r['file']
        assert f.is_file() and not f.is_symlink() and hashlib.sha256(f.read_bytes()).hexdigest()==r['sha256']
    def download(x):
        q=x['qid'];u=urllib.parse.urlsplit(x['poster_url'])
        assert QID.fullmatch(q) and u.scheme=='https' and u.hostname in ('upload.wikimedia.org','thumb.wikimedia.org') and not u.username and not u.password and u.path.startswith('/wikipedia/commons/') and not u.query and not u.fragment
        assert x['license'].lower() in PD and int(x['page_id'])>0
        assert x['source_url']=='https://commons.wikimedia.org/?curid='+str(x['page_id'])
        if stop.is_set():return q,None,'provider paused'
        try:
            with requests.get(x['poster_url'],headers={'User-Agent':'AToMAN offline image archive/1.0 (https://www.atoman.org/about)'},stream=True,timeout=(4,7),allow_redirects=False) as r:
                if r.status_code==429:stop.set()
                if r.status_code!=200:return q,None,'HTTP '+str(r.status_code)
                buf=bytearray()
                for c in r.iter_content(65536):
                    buf.extend(c)
                    if len(buf)>MAX_SIZE:return q,None,'too large'
            data=bytes(buf)
            ext='jpg' if data.startswith(b'\xff\xd8\xff') else 'png' if data.startswith(b'\x89PNG\r\n\x1a\n') else None
            if not ext:return q,None,'invalid image'
            h=hashlib.sha256(data).hexdigest()
            name=q+'-'+h[:16]+'.'+ext
            target=a.out/name
            if target.exists():
                assert not target.is_symlink() and hashlib.sha256(target.read_bytes()).hexdigest()==h
            else:
                tmp=target.with_suffix('.part')
                with tmp.open('xb') as f:f.write(data)
                tmp.replace(target)
            return q,dict(qid=q,file=name,sha256=h,source_id=str(x['page_id']),source_url=x['source_url'],license=x['license'],previous_url=x['poster_url'],bytes=len(data)),None
        except requests.RequestException as e:return q,None,type(e).__name__
    batch=[x for x in rows if x['qid'] not in completed][:a.limit]
    failures=[]
    with ThreadPoolExecutor(max_workers=3) as pool:
        for q,r,e in pool.map(download,batch):
            if r:completed[q]=r
            else:failures.append({'qid':q,'error':e})
    tmp=manifest.with_suffix('.tmp')
    tmp.write_text(json.dumps(list(completed.values()),ensure_ascii=False,indent=2)+'\n')
    tmp.replace(manifest)
    print(json.dumps({'total':len(rows),'saved':len(completed),'bytes':sum(r['bytes'] for r in completed.values()),'failed':failures},ensure_ascii=False))
if __name__=='__main__':main()
