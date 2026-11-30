#!/usr/bin/env python3
"""Build resumable CC0 seed JSONL from Wikidata; no images or ratings."""
import argparse, datetime, hashlib, json, pathlib, re, sys, time
import urllib.error, urllib.parse, urllib.request
from collections import Counter

UA = "AToMAN Movie Catalog/0.1 (https://www.atoman.org; support@atoman.org)"
LANGS = ("zh-cn", "zh-hans", "zh", "zh-tw", "zh-hant", "en")
QID = re.compile(r"Q[1-9][0-9]*$")
NUM = re.compile(r"[1-9][0-9]*$")
IMDB = re.compile(r"tt[0-9]{7,12}$")
GENRE_NAMES = {
    "action film": "action", "action": "action", "adventure film": "adventure",
    "adventure": "adventure", "animated film": "animation", "animation": "animation",
    "animated television series": "animation", "comedy": "comedy", "comedy film": "comedy",
    "crime film": "crime", "crime fiction": "crime", "documentary film": "documentary",
    "documentary": "documentary", "drama film": "drama", "drama": "drama",
    "family film": "family", "fantasy film": "fantasy", "fantasy": "fantasy",
    "historical film": "history", "historical drama": "history", "horror film": "horror",
    "horror": "horror", "musical film": "music", "musical": "music",
    "mystery film": "mystery", "mystery fiction": "mystery",
    "romance film": "romance", "romantic film": "romance", "romance": "romance",
    "science fiction film": "science_fiction", "science fiction": "science_fiction",
    "thriller film": "thriller", "thriller": "thriller", "war film": "war",
    "western film": "western", "western": "western", "reality television": "reality",
    "talk show": "talk",
}

def atomic_json(path, data):
    temp = path.with_suffix(path.suffix + ".tmp")
    temp.write_text(json.dumps(data, ensure_ascii=False, separators=(",", ":")), encoding="utf-8")
    temp.replace(path)

def fetch(base, params, cache, timeout=20):
    url = base + "?" + urllib.parse.urlencode(params)
    path = cache / (hashlib.sha256(url.encode()).hexdigest() + ".json")
    if path.exists():
        return json.loads(path.read_text(encoding="utf-8"))
    req = urllib.request.Request(url, headers={"User-Agent": UA, "Accept": "application/json"})
    # Stop on rate limits and other failures; rerun resumes completed requests.
    try:
        with urllib.request.urlopen(req, timeout=timeout) as response:
            payload = json.load(response)
    except urllib.error.HTTPError as e:
        raise RuntimeError(f"HTTP {e.code}; retry-after={e.headers.get('Retry-After', 'unspecified')}; stopped") from e
    if not isinstance(payload, dict) or "error" in payload:
        raise RuntimeError("Wikidata returned an error; stopped without caching it")
    atomic_json(path, payload)
    time.sleep(1.1)
    return payload

def values(entity, prop):
    claims = [x for x in entity.get("claims", {}).get(prop, []) if x.get("rank") != "deprecated" and x.get("mainsnak", {}).get("snaktype") == "value"]
    preferred = [x for x in claims if x.get("rank") == "preferred"]
    return [x["mainsnak"]["datavalue"]["value"] for x in (preferred or claims) if "datavalue" in x.get("mainsnak", {})]

def strings(entity, prop, regex):
    return sorted({v for v in values(entity, prop) if isinstance(v, str) and regex.fullmatch(v)})

def refs(entity, prop):
    return list(dict.fromkeys(v["id"] for v in values(entity, prop) if isinstance(v, dict) and QID.fullmatch(v.get("id", ""))))

def label(entity, languages=LANGS):
    return next((entity.get("labels", {}).get(lang, {}).get("value", "") for lang in languages if entity.get("labels", {}).get(lang, {}).get("value")), "")

def metadata_date(entity, kind):
    dates = []
    date_values = values(entity, "P577")
    if kind == "tv":
        date_values += values(entity, "P580")
    for v in date_values:
        if not isinstance(v, dict) or v.get("precision", 0) < 9 or not v.get("calendarmodel", "").endswith("Q1985727"):
            continue
        m = re.fullmatch(r"\+([0-9]{4})-([0-9]{2})-([0-9]{2})T.*", v.get("time", ""))
        if not m:
            continue
        year, month, day = map(int, m.groups())
        if not 1850 <= year <= 2100:
            continue
        exact = ""
        if v["precision"] >= 11:
            try:
                exact = datetime.date(year, month, day).isoformat()
            except ValueError:
                continue
        dates.append((year, month or 13, day or 32, exact))
    if not dates:
        return None, ""
    year, _, _, exact = min(dates)
    return year, exact

def runtime(entity):
    unit_factor = {"Q7727": 1, "Q25235": 1/60, "Q25236": 60}
    for v in values(entity, "P2047"):
        if not isinstance(v, dict):
            continue
        try:
            n = round(float(v["amount"]) * unit_factor[v["unit"].rsplit("/",1)[-1]])
            if 1 <= n <= 1440:
                return n
        except (ValueError, KeyError, TypeError, OverflowError):
            pass
    return None

def get_entities(ids, cache):
    out = {}
    ids = sorted(set(ids), key=lambda q: int(q[1:]))
    for i in range(0, len(ids), 10):
        group = ids[i:i+10]
        response = fetch("https://www.wikidata.org/w/api.php", {
            "action": "wbgetentities", "ids": "|".join(group), "props": "labels|aliases|claims|sitelinks",
            "languages": "|".join(LANGS), "sitefilter": "zhwiki|enwiki", "format": "json", "maxlag": 5,
        }, cache)
        for qid, entity in response.get("entities", {}).items():
            if QID.fullmatch(qid) and "missing" not in entity and entity.get("id") == qid:
                out[qid] = entity
    return out

def get_sparse_related(ids, cache):
    """Query only relevant statements, instead of full claim/reference dumps."""
    out = {}
    ids = sorted(set(ids), key=lambda q: int(q[1:]))
    def claim(prop, value):
        return {"rank":"normal","mainsnak":{"snaktype":"value","datavalue":{"value":value}}}
    for i in range(0,len(ids),50):
        group = ids[i:i+50]
        query = ('SELECT ?item ?zh ?en ?human ?tmdb ?country WHERE { VALUES ?item { '
                 +' '.join('wd:'+q for q in group)+' } '
                 +'OPTIONAL { ?item rdfs:label ?zh FILTER(LANG(?zh)="zh") } '
                 +'OPTIONAL { ?item rdfs:label ?en FILTER(LANG(?en)="en") } '
                 +'OPTIONAL { ?item wdt:P31 wd:Q5 . BIND(true AS ?human) } '
                 +'OPTIONAL { ?item wdt:P4985 ?tmdb } OPTIONAL { ?item wdt:P297 ?country } }')
        result = fetch("https://query.wikidata.org/sparql",{"query":query,"format":"json"},cache,timeout=18)
        for row in result["results"]["bindings"]:
            qid = row["item"]["value"].rsplit("/",1)[-1]
            if qid not in group:
                continue
            entity = out.setdefault(qid,{"id":qid,"labels":{},"claims":{}})
            for lang in ("zh","en"):
                if lang in row:
                    entity["labels"][lang]={"value":row[lang]["value"]}
            for field,prop in (("human","P31"),("tmdb","P4985"),("country","P297")):
                if field not in row:
                    continue
                value = {"id":"Q5"} if field=="human" else row[field]["value"]
                entry = claim(prop,value)
                items = entity["claims"].setdefault(prop,[])
                if entry not in items:
                    items.append(entry)
    return out

def normalize(work, kind, entities):
    qid = work["id"]
    p = "P4947" if kind == "movie" else "P4983"
    other = "P4983" if kind == "movie" else "P4947"
    tmdb_ids = strings(work, p, NUM)
    imdb_ids = strings(work, "P345", IMDB)
    # Ambiguous identifiers are deliberately excluded, not guessed.
    if len(tmdb_ids) != 1 or strings(work, other, NUM) or len(imdb_ids) > 1:
        return None
    title = label(work)
    if not title or len(title) > 300:
        return None
    original = next((v.get("text", "") for v in values(work, "P1476") if isinstance(v, dict) and v.get("text")), "")
    if not original:
        original = label(work, ("en",))
    aliases = sorted({v.get("value", "").strip() for lang in LANGS for v in work.get("aliases", {}).get(lang, []) if v.get("value", "").strip()} | {label(work,(lang,)) for lang in LANGS})
    aliases = [v for v in aliases if v and len(v) <= 300 and v not in (title, original)][:40]
    year, date = metadata_date(work,kind)
    genre_entities = refs(work, "P136") + refs(work, "P31")
    genres = sorted({GENRE_NAMES[n] for g in genre_entities for n in [label(entities.get(g, {}), ("en",)).lower()] if n in GENRE_NAMES})
    countries = sorted({code for c in refs(work, "P495") for code in strings(entities.get(c,{}), "P297", re.compile(r"[A-Z]{2}$"))})
    people = []
    for prop, role, limit in (("P57","director",5),("P58","screenplay",5),("P161","actor",10)):
        for pid in refs(work, prop)[:limit]:
            person = entities.get(pid, {})
            name = label(person)
            tmdb_person = strings(person,"P4985",NUM)
            if not name or len(name)>300 or len(tmdb_person)!=1 or "Q5" not in refs(person,"P31"):
                continue
            people.append({"qid":pid,"name":name,"role":role,"tmdb_id":tmdb_person[0] if tmdb_person else ""})
    return {"qid": qid, "kind":kind, "title":title, "original_title":original[:300], "release_year":year,
            "release_date":date, "runtime_minutes":runtime(work), "genres":genres, "countries":countries,
            "aliases":aliases, "imdb_id":imdb_ids[0] if imdb_ids else "", "tmdb_id":tmdb_ids[0], "people":people}

def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--kind", choices=("movie","tv"), required=True)
    parser.add_argument("--limit", type=int, default=40)
    parser.add_argument("--ids", help="comma-separated verified QIDs; bypass discovery")
    parser.add_argument("--cache", type=pathlib.Path, required=True)
    parser.add_argument("--output", type=pathlib.Path, required=True)
    parser.add_argument("--sparse-related", action="store_true", help="download only relevant related-entity properties")
    parser.add_argument("--cached-related", action="store_true", help="use cached related entities only; incomplete metadata can be enriched later")
    args = parser.parse_args()
    if not 1 <= args.limit <= 200:
        parser.error("limit must be 1–200")
    args.cache.mkdir(parents=True, exist_ok=True)
    args.output.parent.mkdir(parents=True, exist_ok=True)
    if args.ids:
        ids = args.ids.split(",")
        if not all(QID.fullmatch(x) for x in ids) or len(ids)>200:
            parser.error("invalid QIDs")
    else:
        prop = "P4947" if args.kind=="movie" else "P4983"
        # A bounded sample, not a global popularity ranking.
        query = 'SELECT DISTINCT ?item WHERE { ?item wdt:'+prop+' ?tmdb ; rdfs:label ?label . FILTER(LANG(?label) = "zh") } LIMIT '+str(args.limit)
        result = fetch("https://query.wikidata.org/sparql", {"query":query,"format":"json"},args.cache,timeout=18)
        ids = list(dict.fromkeys(row["item"]["value"].rsplit("/",1)[-1] for row in result["results"]["bindings"]))
        ids = [x for x in ids if QID.fullmatch(x)]
    print(f"discovered={len(ids)} kind={args.kind}",flush=True)
    works = get_entities(ids,args.cache)
    print(f"work_entities={len(works)}",flush=True)
    related = set()
    for w in works.values():
        for p,limit in (("P495",20),("P136",20),("P31",20),("P57",5),("P58",5),("P161",10)):
            related.update(refs(w,p)[:limit])
    if args.cached_related:
        entities = {}
        for path in args.cache.glob("*.json"):
            data = json.loads(path.read_text(encoding="utf-8"))
            entities.update({q:v for q,v in data.get("entities", {}).items() if q in related and "missing" not in v})
    elif args.sparse_related:
        entities = get_sparse_related(related,args.cache)
    else:
        entities = get_entities(related,args.cache)
    print(f"related_entities={len(entities)}",flush=True)
    records = [r for q in ids if q in works for r in [normalize(works[q],args.kind,entities)] if r]
    # Exclude conflicting source IDs within the same export.
    counts = Counter(r["tmdb_id"] for r in records)
    imdb_counts = Counter(r["imdb_id"] for r in records if r["imdb_id"])
    records = [r for r in records if counts[r["tmdb_id"]]==1 and (not r["imdb_id"] or imdb_counts[r["imdb_id"]]==1)]
    if not records:
        raise RuntimeError("no valid records; output not replaced")
    temp = args.output.with_suffix(args.output.suffix+".tmp")
    with temp.open("w",encoding="utf-8") as fp:
        for record in records:
            fp.write(json.dumps(record,ensure_ascii=False,separators=(",",":"))+"\n")
    temp.replace(args.output)
    print(f"exported={len(records)} skipped={len(ids)-len(records)} credits={sum(len(r['people']) for r in records)} output={args.output}",flush=True)

if __name__=="__main__":
    try:
        main()
    except Exception as e:
        print("STOP:",e,file=sys.stderr)
        sys.exit(1)
