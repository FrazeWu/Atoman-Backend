package timeline

import (
	"encoding/json"
	"strings"
	"time"

	"atoman/internal/model"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var seedNamespace = uuid.MustParse("7f2b4b7e-4b3a-4b4e-8d95-4c0a37410770")

func seedID(key string) uuid.UUID {
	return uuid.NewSHA1(seedNamespace, []byte("atoman-timeline:"+key))
}

func seedSources(entries ...map[string]string) json.RawMessage {
	raw, _ := json.Marshal(entries)
	return json.RawMessage(raw)
}

func seedJSON(v any) json.RawMessage {
	raw, _ := json.Marshal(v)
	return json.RawMessage(raw)
}

func intPtr(v int) *int       { return &v }
func floatPtr(v float64) *float64 { return &v }
func idPtr(v uuid.UUID) *uuid.UUID { return &v }

// EnsureSpringAutumnBaseline idempotently seeds the Spring & Autumn period (-770..-403)
// historical atlas, ancient/modern gazetteer, polities, events, person trajectories,
// causal graph, and featured multi-track curated timeline.
func EnsureSpringAutumnBaseline(db *gorm.DB, ownerID uuid.UUID) error {
	if db == nil {
		return nil
	}
	if ownerID == uuid.Nil {
		ownerID = seedID("system-curator")
	}
	if db.Migrator().HasTable(&model.User{}) {
		var existing model.User
		if err := db.Select("uuid").First(&existing, "uuid = ?", ownerID).Error; err != nil {
			curator := model.User{
				UUID:        ownerID,
				Username:    "timeline_curator",
				DisplayName: "历史编年馆",
				Email:       "timeline-curator@atoman.local",
				Password:    "!disabled",
				Role:        "admin",
				IsActive:    true,
			}
			if createErr := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&curator).Error; createErr == nil {
				var resolved model.User
				if err2 := db.Select("uuid").First(&resolved, "username = ?", curator.Username).Error; err2 == nil {
					ownerID = resolved.UUID
				}
			}
		}
	}

	var layerCount int64
	if err := db.Model(&model.TimelineGeoLayer{}).Where("slug = ?", "spring-autumn-polities").Count(&layerCount).Error; err == nil && layerCount > 0 {
		return nil
	}

	return db.Transaction(func(tx *gorm.DB) error {
		if err := seedSpringAutumnTx(tx, ownerID); err != nil {
			return err
		}
		if tx.Dialector.Name() == "postgres" {
			SyncSeedPostGISColumns(tx)
		}
		return nil
	})
}

func SyncSeedPostGISColumns(db *gorm.DB) {
	if db == nil || db.Dialector.Name() != "postgres" {
		return
	}
	var extSchema string
	if err := db.Raw(`SELECT n.nspname FROM pg_extension e JOIN pg_namespace n ON n.oid = e.extnamespace WHERE e.extname = 'postgis'`).Scan(&extSchema).Error; err != nil || extSchema == "" {
		return
	}
	_ = db.Exec(`UPDATE timeline_places SET geom = ` + extSchema + `.ST_SetSRID(` + extSchema + `.ST_MakePoint(longitude, latitude), 4326) WHERE geom IS NULL AND deleted_at IS NULL`).Error
	_ = db.Exec(`UPDATE timeline_events SET geom = ` + extSchema + `.ST_SetSRID(` + extSchema + `.ST_MakePoint(longitude, latitude), 4326) WHERE geom IS NULL AND latitude IS NOT NULL AND longitude IS NOT NULL AND deleted_at IS NULL`).Error
	_ = db.Exec(`UPDATE person_locations SET geom = ` + extSchema + `.ST_SetSRID(` + extSchema + `.ST_MakePoint(longitude, latitude), 4326) WHERE geom IS NULL AND deleted_at IS NULL`).Error
	_ = db.Exec(`UPDATE timeline_geo_features SET feature_geom = ` + extSchema + `.ST_SetSRID(` + extSchema + `.ST_GeomFromGeoJSON(geo_json_text), 4326) WHERE feature_geom IS NULL AND geo_json_text <> '' AND deleted_at IS NULL`).Error
}

func seedSpringAutumnTx(tx *gorm.DB, ownerID uuid.UUID) error {
	srcZuo := map[string]string{"title": "《春秋左氏传》", "source_type": "classical"}
	srcShiJi := map[string]string{"title": "《史记》（周本纪·十二诸侯年表·世家）", "source_type": "classical"}
	srcTan := map[string]string{"title": "谭其骧主编《中国历史地图集·第一册》（春秋时期）", "source_type": "atlas"}

	// 1. Geo Layers
	polityLayerID := seedID("layer:polities")
	waterLayerID := seedID("layer:waterways")
	layers := []model.TimelineGeoLayer{
		{
			Base:           model.Base{ID: polityLayerID},
			Slug:           "spring-autumn-polities",
			Name:           "春秋诸侯疆域与三家分晋",
			LayerKind:      "polity_territory",
			Description:    "覆盖公元前 770 年平王东迁至前 403 年三家分晋的诸侯实控范围逐年演变",
			MinYear:        -770,
			MaxYear:        -403,
			DefaultVisible: true,
			SortOrder:      1,
		},
		{
			Base:           model.Base{ID: waterLayerID},
			Slug:           "pre-qin-waterways",
			Name:           "先秦古水系与禹河故道",
			LayerKind:      "waterway",
			Description:    "春秋时期黄河（禹河/宿胥口北流故道）、济水、淮水、汉水、长江、汾水、渭水干道",
			MinYear:        -770,
			MaxYear:        -403,
			DefaultVisible: true,
			SortOrder:      2,
		},
	}
	for _, layer := range layers {
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&layer).Error; err != nil {
			return err
		}
	}

	// 2. Ancient/Modern Gazetteer Places
	type placeSeed struct {
		key, name, modern, admin, ptype, desc string
		lat, lng                              float64
		altNames                              []struct{ name, era string; from, to int }
	}
	placeSeeds := []placeSeed{
		{
			key: "luoyi", name: "洛邑", modern: "洛阳", admin: "河南省洛阳市", ptype: "capital", lat: 34.6200, lng: 112.4540,
			desc: "东周王都，分王城与成周，平王东迁及周王室朝会核心",
			altNames: []struct{ name, era string; from, to int }{{"王城", "东周前期", -770, -516}, {"成周", "敬王以后", -516, -256}},
		},
		{
			key: "jiang", name: "绛（翼）", modern: "翼城西南", admin: "山西省临汾市翼城县", ptype: "capital", lat: 35.7200, lng: 111.7100,
			desc: "晋献公至晋景公早期晋国国都",
			altNames: []struct{ name, era string; from, to int }{{"翼", "春秋早期", -770, -669}, {"故绛", "迁新田后", -585, -403}},
		},
		{
			key: "xintian", name: "新田", modern: "侯马", admin: "山西省临汾市侯马市", ptype: "capital", lat: 35.6190, lng: 111.3550,
			desc: "前 585 年晋景公迁此，仍称绛，今侯马晋国遗址存宗庙与盟誓遗址",
			altNames: []struct{ name, era string; from, to int }{{"新绛", "春秋中后期", -585, -376}},
		},
		{
			key: "linzi", name: "临淄", modern: "淄博临淄", admin: "山东省淄博市临淄区", ptype: "capital", lat: 36.8260, lng: 118.3090,
			desc: "春秋五霸首霸齐国都城，稷下学宫故地",
		},
		{
			key: "ying", name: "郢", modern: "荆州纪南城", admin: "湖北省荆州市荆州区", ptype: "capital", lat: 30.4350, lng: 112.1900,
			desc: "楚国长期国都，前 506 年吴军入郢一度残破",
		},
		{
			key: "yong", name: "雍", modern: "宝鸡凤翔", admin: "陕西省宝鸡市凤翔区", ptype: "capital", lat: 34.5210, lng: 107.3960,
			desc: "秦德公迁都于雍，秦穆公以此为基定霸西戎",
		},
		{
			key: "qufu", name: "曲阜", modern: "济宁曲阜", admin: "山东省济宁市曲阜市", ptype: "capital", lat: 35.5960, lng: 116.9910,
			desc: "鲁国国都，礼乐文化渊薮，孔子故里",
		},
		{
			key: "shangqiu", name: "商丘", modern: "商丘睢阳", admin: "河南省商丘市", ptype: "capital", lat: 34.4380, lng: 115.6560,
			desc: "宋国国都，殷商遗民之宗国，二次弭兵之会地",
		},
		{
			key: "xinzheng", name: "新郑", modern: "郑州新郑", admin: "河南省郑州市新郑市", ptype: "capital", lat: 34.3950, lng: 113.7360,
			desc: "郑国国都，郑庄公小霸与子产执政革新之地",
		},
		{
			key: "zhaoge", name: "朝歌", modern: "鹤壁淇县", admin: "河南省鹤壁市淇县", ptype: "capital", lat: 35.6080, lng: 114.1980,
			desc: "卫国旧都，后迁楚丘、帝丘（今濮阳）",
			altNames: []struct{ name, era string; from, to int }{{"楚丘", "卫戴公·文公", -660, -629}, {"帝丘", "卫成公后", -629, -241}},
		},
		{
			key: "ji", name: "蓟", modern: "北京西南", admin: "北京市丰台区至西城区", ptype: "capital", lat: 39.8950, lng: 116.3600,
			desc: "燕国都城，控扼太行北麓与幽燕通道",
		},
		{
			key: "gusu", name: "姑苏（吴）", modern: "苏州", admin: "江苏省苏州市", ptype: "capital", lat: 31.3000, lng: 120.6190,
			desc: "吴国国都，阖闾命伍子胥筑阖闾大城",
		},
		{
			key: "kuaiji", name: "会稽", modern: "绍兴", admin: "浙江省绍兴市", ptype: "capital", lat: 29.9950, lng: 120.5820,
			desc: "越国国都，勾践卧薪尝胆生聚教训之所",
		},
		{
			key: "jinyang", name: "晋阳", modern: "太原晋源", admin: "山西省太原市晋源区", ptype: "settlement", lat: 37.7210, lng: 112.4600,
			desc: "赵简子、赵襄子筑城，前 453 年韩魏倒戈灭智伯决定三家分晋格局",
		},
		{
			key: "anyi", name: "安邑", modern: "运城夏县", admin: "山西省运城市夏县", ptype: "settlement", lat: 35.1410, lng: 111.1750,
			desc: "魏氏核心城邑与早期都城",
		},
		{
			key: "handan", name: "邯郸", modern: "邯郸", admin: "河北省邯郸市", ptype: "settlement", lat: 36.6120, lng: 114.4900,
			desc: "晋东重镇，赵氏经略河北枢纽",
		},
		{
			key: "yangdi", name: "阳翟", modern: "禹州", admin: "河南省许昌市禹州市", ptype: "settlement", lat: 34.1550, lng: 113.4700,
			desc: "韩氏重镇与初立诸侯都城",
		},
		{
			key: "xuge", name: "繻葛", modern: "长葛东北", admin: "河南省许昌市长葛市", ptype: "battlefield", lat: 34.2350, lng: 113.8600,
			desc: "前 707 年郑庄公败周桓王军，射中周王肩，东周礼崩序幕",
		},
		{
			key: "kuiqiu", name: "葵丘", modern: "兰考东", admin: "河南省开封市兰考县", ptype: "settlement", lat: 34.8150, lng: 114.9200,
			desc: "前 651 年齐桓公九合诸侯代表性会盟地",
		},
		{
			key: "hongshui", name: "泓水", modern: "柘城西北", admin: "河南省商丘市柘城县", ptype: "battlefield", lat: 34.1100, lng: 115.2700,
			desc: "前 638 年宋楚泓水之战旧址",
		},
		{
			key: "chengpu", name: "城濮", modern: "鄄城西南", admin: "山东省菏泽市鄄城县", ptype: "battlefield", lat: 35.4280, lng: 115.4120,
			desc: "前 632 年晋楚城濮决战，晋文公退避三舍大败子玉",
		},
		{
			key: "jiantu", name: "践土", modern: "原阳西南", admin: "河南省新乡市原阳县", ptype: "settlement", lat: 34.9780, lng: 113.8120,
			desc: "前 632 年五月城濮胜后践土之盟会址，周襄王策命晋侯为侯伯",
		},
		{
			key: "yao", name: "崤山", modern: "洛宁至陕州", admin: "河南省三门峡市卢氏·陕州区交界", ptype: "pass", lat: 34.4600, lng: 111.4900,
			desc: "晋秦崤函险关，前 627 年晋伏击秦军三帅全军覆没",
		},
		{
			key: "bi", name: "邲", modern: "荥阳东北", admin: "河南省郑州市荥阳市", ptype: "battlefield", lat: 34.8550, lng: 113.4800,
			desc: "前 597 年楚庄王败晋荀林父，问鼎中原鼎盛之役",
		},
		{
			key: "yanling", name: "鄢陵", modern: "鄢陵西北", admin: "河南省许昌市鄢陵县", ptype: "battlefield", lat: 34.1200, lng: 114.1100,
			desc: "前 575 年晋厉公败楚共王之战，晋国重振中原霸权",
		},
		{
			key: "boju", name: "柏举", modern: "麻城东北", admin: "湖北省黄冈市麻城市", ptype: "battlefield", lat: 31.2200, lng: 115.0500,
			desc: "前 506 年吴王阖闾、伍子胥、孙武破楚长驱入郢关键战役",
		},
		{
			key: "huangchi", name: "黄池", modern: "封丘西南", admin: "河南省新乡市封丘县", ptype: "settlement", lat: 34.9900, lng: 114.4000,
			desc: "前 482 年吴王夫差北上与晋定公争盟主之所",
		},
	}

	placeMap := make(map[string]uuid.UUID, len(placeSeeds))
	for _, ps := range placeSeeds {
		pid := seedID("place:" + ps.key)
		placeMap[ps.key] = pid
		place := model.TimelinePlace{
			Base:            model.Base{ID: pid},
			UserID:          ownerID,
			CanonicalName:   ps.name,
			ModernName:      ps.modern,
			ModernAdminPath: ps.admin,
			PlaceType:       ps.ptype,
			Latitude:        ps.lat,
			Longitude:       ps.lng,
			Description:     ps.desc,
			SourcesJSON:     seedSources(srcTan, srcZuo),
			ProtectionLevel: "open",
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&place).Error; err != nil {
			return err
		}
		for _, alt := range ps.altNames {
			f, t := alt.from, alt.to
			pn := model.TimelinePlaceName{
				Base:          model.Base{ID: seedID("placename:" + ps.key + ":" + alt.name)},
				PlaceID:       pid,
				Name:          alt.name,
				EraLabel:      alt.era,
				ValidFromYear: &f,
				ValidToYear:   &t,
				SourcesJSON:   seedSources(srcTan),
			}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&pn).Error; err != nil {
				return err
			}
		}
	}

	// 3. Polities
	type politySeed struct {
		key, name, ptype, capKey, color, desc string
		from, to                              int
		aliases                               []string
	}
	politySeeds := []politySeed{
		{"zhou", "东周王室", "dynasty", "luoyi", "#b4842a", "周平王东迁洛邑后共主王室，礼乐法度名义宗主", -770, -256, []string{"周", "周朝", "周王室"}},
		{"jin", "晋国", "state", "xintian", "#7a3e65", "姬姓诸侯大国，历曲沃代翼、文公称霸、悼公复霸，至前403年正式一分为三", -770, -376, []string{"晋"}},
		{"qi", "齐国", "state", "linzi", "#2b5b84", "姜姓齐国与田氏代齐，齐桓公首创九合诸侯之霸", -770, -221, []string{"齐", "姜齐"}},
		{"chu", "楚国", "state", "ying", "#a64438", "芈姓荆楚南服大国，楚庄王饮马黄河、问鼎中原", -770, -223, []string{"楚", "荆楚"}},
		{"qin", "秦国", "state", "yong", "#334155", "嬴姓秦国，秦穆公东进受阻后称霸西戎，奠定关中基业", -770, -207, []string{"秦"}},
		{"lu", "鲁国", "state", "qufu", "#2f7671", "周公之后，保留周礼典制最完备，《春秋》以鲁公纪年", -770, -256, []string{"鲁"}},
		{"song", "宋国", "state", "shangqiu", "#8a6d3b", "微子启封国，宋襄公图霸泓水，向戌主倡两次弭兵", -770, -286, []string{"宋"}},
		{"zheng", "郑国", "state", "xinzheng", "#5b4b8a", "地居中原四战之地，郑庄公小霸、子产铸刑书开成文法之先", -770, -375, []string{"郑"}},
		{"wei_state", "卫国", "state", "zhaoge", "#4c7260", "康叔之后，经历狄患迁楚丘、帝丘，孔子周游最久之地", -770, -209, []string{"卫"}},
		{"yan", "燕国", "state", "ji", "#475569", "召公之后，屏藩北疆，贯通燕齐辽西", -770, -222, []string{"燕"}},
		{"wu", "吴国", "state", "gusu", "#1d4ed8", "寿梦以后崛起东南，阖闾柏举入郢、夫差黄池称霸，前 473 年亡于越", -585, -473, []string{"吴", "句吴"}},
		{"yue", "越国", "state", "kuaiji", "#0f766e", "勾践十年生聚十年教训，前 473 年灭吴称霸江淮", -510, -306, []string{"越", "于越"}},
		{"wei", "魏国", "state", "anyi", "#6d28d9", "三家分晋主力之一，魏文侯率先变法图强", -453, -225, []string{"魏", "梁"}},
		{"zhao", "赵国", "state", "handan", "#be123c", "晋阳保卫战后确立晋北河北基业，前 403 年正式封侯", -453, -222, []string{"赵"}},
		{"han", "韩国", "state", "yangdi", "#b45309", "三家分晋之一，扼守中原嵩洛枢要", -453, -230, []string{"韩"}},
	}
	polityMap := make(map[string]uuid.UUID, len(politySeeds))
	for _, ps := range politySeeds {
		id := seedID("polity:" + ps.key)
		polityMap[ps.key] = id
		capID := placeMap[ps.capKey]
		pol := model.TimelinePolity{
			Base:            model.Base{ID: id},
			UserID:          ownerID,
			Name:            ps.name,
			PolityType:      ps.ptype,
			StartYear:       ps.from,
			EndYear:         ps.to,
			CapitalPlaceID:  &capID,
			ColorHex:        ps.color,
			Description:     ps.desc,
			SourcesJSON:     seedSources(srcShiJi, srcTan),
			ProtectionLevel: "open",
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&pol).Error; err != nil {
			return err
		}
		for _, a := range ps.aliases {
			pa := model.TimelinePolityAlias{
				Base:     model.Base{ID: seedID("polityalias:" + ps.key + ":" + a)},
				PolityID: id,
				Alias:    a,
			}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&pa).Error; err != nil {
				return err
			}
		}
	}

	// 4. Geo Features (Territories -770..-403 + Pre-Qin Waterways)
	type geoFeatSeed struct {
		key, polKey, name, modern, color, gtype, geojson, note string
		layerID                                               uuid.UUID
		from, to                                              int
	}
	geoSeeds := []geoFeatSeed{
		// 周王室
		{"zhou-1", "zhou", "周王室（王城）", "洛阳一带", "#b4842a", "Polygon", `{"type":"Polygon","coordinates":[[[111.7,34.4],[113.1,34.4],[113.1,35.0],[111.7,35.0],[111.7,34.4]]]}`, "平王东迁洛邑王城，畿内版图收缩", polityLayerID, -770, -516},
		{"zhou-2", "zhou", "周王室（成周）", "洛阳一带", "#b4842a", "Polygon", `{"type":"Polygon","coordinates":[[[111.9,34.45],[113.0,34.45],[113.0,34.95],[111.9,34.95],[111.9,34.45]]]}`, "敬王移居成周城，晋合诸侯城成周", polityLayerID, -515, -403},
		// 晋及其三家分晋演变
		{"jin-1", "jin", "晋国（早期）", "晋南汾河谷地", "#7a3e65", "Polygon", `{"type":"Polygon","coordinates":[[[110.4,35.2],[112.2,35.2],[112.4,36.2],[111.6,36.8],[110.6,36.3],[110.4,35.2]]]}`, "晋室与曲沃并立阶段，主控临汾盆地", polityLayerID, -770, -678},
		{"jin-2", "jin", "晋国（献公拓土）", "晋中南至崤函", "#7a3e65", "Polygon", `{"type":"Polygon","coordinates":[[[110.2,34.7],[113.4,34.9],[113.6,36.8],[112.2,37.8],[110.5,37.2],[110.2,34.7]]]}`, "曲沃并晋并假道伐虢，夺取崤函与太原盆地南缘", polityLayerID, -677, -632},
		{"jin-3", "jin", "晋国（文公定霸）", "晋中南·豫北·冀南", "#7a3e65", "Polygon", `{"type":"Polygon","coordinates":[[[110.2,34.7],[114.6,35.1],[114.8,37.9],[112.5,38.4],[110.4,37.6],[110.2,34.7]]]}`, "前 632 年城濮大捷，获南阳与河东沃野", polityLayerID, -631, -585},
		{"jin-4", "jin", "晋国（新田盛期）", "晋全境至太行东西", "#7a3e65", "Polygon", `{"type":"Polygon","coordinates":[[[110.2,34.7],[115.0,35.2],[114.8,38.6],[112.2,38.8],[110.3,37.6],[110.2,34.7]]]}`, "前 585 年迁都新田，平群狄并拓晋北", polityLayerID, -584, -454},
		{"jin-5", "jin", "晋公室残余（绛田）", "山西侯马周边", "#946181", "Polygon", `{"type":"Polygon","coordinates":[[[110.9,35.4],[111.9,35.4],[111.9,36.0],[110.9,36.0],[110.9,35.4]]]}`, "前 453 年灭智后晋国实权尽归韩赵魏三卿", polityLayerID, -453, -404},
		{"wei-1", "wei", "魏氏采邑与实控区", "晋西南·豫北", "#6d28d9", "Polygon", `{"type":"Polygon","coordinates":[[[110.3,34.7],[114.4,34.6],[114.3,36.0],[111.1,36.0],[110.3,34.7]]]}`, "三家灭智后魏斯拓土西河与邺地", polityLayerID, -453, -404},
		{"zhao-1", "zhao", "赵氏实控区", "晋北·冀南", "#be123c", "Polygon", `{"type":"Polygon","coordinates":[[[111.2,36.1],[115.1,36.1],[114.9,38.7],[111.4,38.7],[111.2,36.1]]]}`, "赵襄子晋阳守成，全控太行北部及邯郸", polityLayerID, -453, -404},
		{"han-1", "han", "韩氏实控区", "上党·郑洛北境", "#b45309", "Polygon", `{"type":"Polygon","coordinates":[[[112.0,34.0],[114.3,34.1],[114.2,35.1],[111.9,35.1],[112.0,34.0]]]}`, "韩氏占上党南缘与颍川要冲", polityLayerID, -453, -404},
		{"wei-403", "wei", "魏国（三家分晋）", "安邑至河西", "#6d28d9", "Polygon", `{"type":"Polygon","coordinates":[[[110.1,34.6],[114.6,34.5],[114.5,36.1],[111.0,36.1],[110.1,34.6]]]}`, "前 403 年周威烈王初命魏斯为诸侯，衔接战国格局", polityLayerID, -403, -403},
		{"zhao-403", "zhao", "赵国（三家分晋）", "晋阳至邯郸", "#be123c", "Polygon", `{"type":"Polygon","coordinates":[[[111.1,36.1],[115.4,36.2],[115.2,38.9],[111.3,38.8],[111.1,36.1]]]}`, "前 403 年周威烈王初命赵籍为诸侯", polityLayerID, -403, -403},
		{"han-403", "han", "韩国（三家分晋）", "阳翟至上党", "#b45309", "Polygon", `{"type":"Polygon","coordinates":[[[112.0,33.7],[114.4,33.9],[114.3,35.1],[111.9,35.1],[112.0,33.7]]]}`, "前 403 年周威烈王初命韩虔为诸侯", polityLayerID, -403, -403},
		// 齐
		{"qi-1", "qi", "齐国（前期）", "鲁北临淄一带", "#2b5b84", "Polygon", `{"type":"Polygon","coordinates":[[[117.3,36.3],[120.5,36.3],[120.6,37.6],[117.5,37.7],[117.3,36.3]]]}`, "春秋早期齐国核心疆域", polityLayerID, -770, -686},
		{"qi-2", "qi", "齐国（霸业东扩）", "山东中北部至半岛", "#2b5b84", "Polygon", `{"type":"Polygon","coordinates":[[[116.8,35.7],[122.0,36.0],[121.8,37.7],[117.2,37.9],[116.8,35.7]]]}`, "齐桓公九合诸侯兼并纪、谭、莱，尽收海岱之利", polityLayerID, -685, -403},
		// 楚
		{"chu-1", "chu", "楚国（荆楚立基）", "江汉平原", "#a64438", "Polygon", `{"type":"Polygon","coordinates":[[[110.2,29.5],[113.8,29.8],[113.5,32.1],[110.3,31.9],[110.2,29.5]]]}`, "楚武王称王，巩固汉水江汉基业", polityLayerID, -770, -670},
		{"chu-2", "chu", "楚国（北进汉淮）", "两湖至淮北", "#a64438", "Polygon", `{"type":"Polygon","coordinates":[[[109.8,28.8],[116.2,29.4],[116.0,33.8],[112.5,33.8],[110.0,32.5],[109.8,28.8]]]}`, "楚成王、楚庄王拓地申息宛叶，问鼎中原", polityLayerID, -669, -506},
		{"chu-3", "chu", "楚国（入郢后及灭陈蔡）", "长江中游至江淮", "#a64438", "Polygon", `{"type":"Polygon","coordinates":[[[109.8,28.5],[118.2,29.5],[117.8,33.9],[113.0,33.7],[110.0,32.4],[109.8,28.5]]]}`, "前 506 年吴军破郢后秦助复国，东进灭陈、蔡、杞", polityLayerID, -505, -403},
		// 秦
		{"qin-1", "qin", "秦国（初定汧渭）", "陇东至关中西部", "#334155", "Polygon", `{"type":"Polygon","coordinates":[[[105.5,34.0],[108.6,34.0],[108.6,35.6],[105.5,35.5],[105.5,34.0]]]}`, "秦襄公护送周室东迁封侯，收复岐丰之地", polityLayerID, -770, -660},
		{"qin-2", "qin", "秦国（霸西戎盛期）", "关中全境至陇东", "#334155", "Polygon", `{"type":"Polygon","coordinates":[[[104.8,33.6],[110.2,34.1],[110.1,36.0],[106.5,36.2],[104.8,35.4],[104.8,33.6]]]}`, "秦穆公定晋乱后遭崤战阻隔，转而开地千里霸西戎", polityLayerID, -659, -403},
		// 鲁、宋、郑、卫、燕
		{"lu-1", "lu", "鲁国", "鲁中南曲阜周边", "#2f7671", "Polygon", `{"type":"Polygon","coordinates":[[[116.2,34.9],[117.8,34.9],[117.7,36.0],[116.1,36.0],[116.2,34.9]]]}`, "东周礼乐宗邦，泰山南麓泗水流域", polityLayerID, -770, -403},
		{"song-1", "song", "宋国", "豫东商丘一带", "#8a6d3b", "Polygon", `{"type":"Polygon","coordinates":[[[114.8,33.7],[116.6,33.8],[116.5,35.0],[114.7,34.9],[114.8,33.7]]]}`, "商族后裔，地当黄淮要冲", polityLayerID, -770, -403},
		{"zheng-1", "zheng", "郑国", "豫中郑州新郑", "#5b4b8a", "Polygon", `{"type":"Polygon","coordinates":[[[113.2,34.0],[114.6,34.0],[114.5,34.9],[113.2,34.9],[113.2,34.0]]]}`, "虎牢、荥泽之间，晋楚争霸必争之地", polityLayerID, -770, -403},
		{"wei-st", "wei_state", "卫国", "豫北冀南黄河两岸", "#4c7260", "Polygon", `{"type":"Polygon","coordinates":[[[113.9,35.1],[115.6,35.2],[115.6,36.2],[114.0,36.1],[113.9,35.1]]]}`, "从朝歌南迁楚丘、帝丘，卫灵公时期名士云集", polityLayerID, -770, -403},
		{"yan-1", "yan", "燕国", "京津保定冀北", "#475569", "Polygon", `{"type":"Polygon","coordinates":[[[115.2,38.8],[118.8,39.0],[118.6,40.7],[115.3,40.5],[115.2,38.8]]]}`, "镇抚北方燕山南麓", polityLayerID, -770, -403},
		// 吴、越
		{"wu-1", "wu", "吴国（入郢至黄池）", "太湖流域至江淮东端", "#1d4ed8", "Polygon", `{"type":"Polygon","coordinates":[[[118.4,30.7],[121.6,30.8],[121.4,32.7],[118.5,32.5],[118.4,30.7]]]}`, "前 585 年通好上国后骤兴，前 506 入郢，前 473 年越灭吴", polityLayerID, -585, -473},
		{"yue-1", "yue", "越国（会稽初期）", "浙北宁绍", "#0f766e", "Polygon", `{"type":"Polygon","coordinates":[[[119.5,28.8],[121.8,29.0],[121.6,30.6],[119.6,30.5],[119.5,28.8]]]}`, "勾践栖息会稽休养生息阶段", polityLayerID, -510, -474},
		{"yue-2", "yue", "越国（灭吴争霸）", "江浙皖苏鲁南", "#0f766e", "Polygon", `{"type":"Polygon","coordinates":[[[118.2,28.8],[121.8,29.0],[121.5,34.3],[118.0,33.9],[118.2,28.8]]]}`, "前 473 年灭吴后徙琅邪与中原诸侯会盟", polityLayerID, -473, -403},

		// Pre-Qin Waterways
		{"riv-yellow", "", "黄河（禹河宿胥口故道）", "先秦黄河", "#356b88", "LineString", `{"type":"LineString","coordinates":[[103.8,36.0],[107.0,40.7],[110.2,39.5],[110.3,34.6],[113.5,34.9],[114.6,35.6],[115.9,36.8],[117.3,38.3],[117.7,39.0]]}`, "前 602 年周定王五年河徙宿胥口北流入渤海", waterLayerID, -770, -403},
		{"riv-yangtze", "", "长江（大江）", "长江干流", "#356b88", "LineString", `{"type":"LineString","coordinates":[[104.6,28.8],[109.5,30.9],[112.2,30.3],[114.3,30.6],[117.2,30.9],[118.8,32.1],[121.4,31.4]]}`, "荆楚、吴、越水师往来大动脉", waterLayerID, -770, -403},
		{"riv-han", "", "汉水", "汉江", "#356b88", "LineString", `{"type":"LineString","coordinates":[[107.1,33.1],[110.8,32.7],[112.1,32.0],[112.6,31.1],[114.3,30.6]]}`, "汉阳诸姬与楚国北上命脉", waterLayerID, -770, -403},
		{"riv-huai", "", "淮水", "淮河", "#356b88", "LineString", `{"type":"LineString","coordinates":[[113.3,32.4],[114.8,32.2],[116.5,32.6],[118.4,33.0],[119.9,34.2]]}`, "东夷、淮夷、吴越与楚中原角力线", waterLayerID, -770, -403},
		{"riv-fen", "", "汾水", "汾河", "#356b88", "LineString", `{"type":"LineString","coordinates":[[112.1,38.4],[112.5,37.7],[111.5,36.1],[111.3,35.6],[110.4,35.5]]}`, "贯穿晋国晋阳、故绛、新田都邑中轴", waterLayerID, -770, -403},
		{"riv-wei", "", "渭水", "渭河", "#356b88", "LineString", `{"type":"LineString","coordinates":[[105.0,34.7],[107.2,34.4],[108.9,34.3],[110.3,34.6]]}`, "秦国关中沃野命脉", waterLayerID, -770, -403},
		{"riv-ji", "", "济水（古四渎之一）", "今小清河及古黄泛段", "#356b88", "LineString", `{"type":"LineString","coordinates":[[112.6,35.0],[114.4,35.0],[115.8,35.5],[117.1,36.7],[118.4,37.2]]}`, "春秋鲁、宋、齐、卫间重要内陆航道", waterLayerID, -770, -403},
	}

	for _, gf := range geoSeeds {
		var polIDPtr *uuid.UUID
		if gf.polKey != "" {
			if id, ok := polityMap[gf.polKey]; ok {
				polIDPtr = &id
			}
		}
		feat := model.TimelineGeoFeature{
			Base:            model.Base{ID: seedID("geofeat:" + gf.key)},
			UserID:          ownerID,
			LayerID:         gf.layerID,
			Name:            gf.name,
			ModernName:      gf.modern,
			PolityID:        polIDPtr,
			ValidFromYear:   gf.from,
			ValidToYear:     gf.to,
			ColorHex:        gf.color,
			GeometryType:    gf.gtype,
			GeoJSONText:     gf.geojson,
			PropertiesJSON:  seedJSON(map[string]any{"layer": gf.layerID}),
			ChangeNote:      gf.note,
			SourcesJSON:     seedSources(srcTan, srcZuo),
			ProtectionLevel: "open",
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&feat).Error; err != nil {
			return err
		}
	}

	// 5. Historical Persons + Aliases + Trajectories
	type personSeed struct {
		key, name, bio, polKey string
		birthY, deathY         int
		tags                   []string
		aliases                []struct{ val, typ string }
	}
	personSeeds := []personSeed{
		{
			key: "jinwengong", name: "晋文公", polKey: "jin", birthY: -697, deathY: -628,
			bio: "姬姓，名重耳，春秋五霸之一。因骊姬之乱流亡列国十九年，前 636 年在秦穆公护送下返晋即位，城濮大胜楚军并践土会盟定霸。",
			tags: []string{"霸主", "政治家", "军事家"},
			aliases: []struct{ val, typ string }{{"重耳", "given"}, {"姬重耳", "given"}, {"晋侯重耳", "title"}},
		},
		{
			key: "kongzi", name: "孔子", polKey: "lu", birthY: -551, deathY: -479,
			bio: "子姓，孔氏，名丘，字仲尼，鲁国陬邑人。儒家学派创始人，倡导礼仁教化，周游卫、宋、陈、蔡、楚叶十四载后返鲁整理六经。",
			tags: []string{"思想家", "教育家", "儒家"},
			aliases: []struct{ val, typ string }{{"孔丘", "given"}, {"仲尼", "courtesy"}, {"孔夫子", "title"}, {"至圣先师", "posthumous"}},
		},
		{
			key: "qihuangong", name: "齐桓公", polKey: "qi", birthY: -716, deathY: -643,
			bio: "姜姓，吕氏，名小白，春秋五霸首霸。任用管仲推行革新，尊王攘夷，前 651 年葵丘会盟达成鼎盛。",
			tags: []string{"霸主", "政治家"},
			aliases: []struct{ val, typ string }{{"小白", "given"}, {"姜小白", "given"}, {"公子小白", "title"}},
		},
		{
			key: "guanzhong", name: "管仲", polKey: "qi", birthY: -723, deathY: -645,
			bio: "姬姓，管氏，名夷吾，字仲。辅助齐桓公相齐四十年，作内政而寄军令，相地而衰征，开创霸业。",
			tags: []string{"改革家", "政治家"},
			aliases: []struct{ val, typ string }{{"管夷吾", "given"}, {"管敬仲", "posthumous"}},
		},
		{
			key: "qinmugong", name: "秦穆公", polKey: "qin", birthY: -683, deathY: -621,
			bio: "嬴姓，名任好。礼贤任用百里奚、蹇叔，纳晋文公归国，崤之战受挫后东出受阻，遂西进并二十国独霸西戎。",
			tags: []string{"霸主", "政治家"},
			aliases: []struct{ val, typ string }{{"任好", "given"}, {"嬴任好", "given"}},
		},
		{
			key: "chuzhuangwang", name: "楚庄王", polKey: "chu", birthY: -630, deathY: -591,
			bio: "芈姓，熊氏，名旅（亦作侣）。即位三年不鸣，一鸣惊人。问鼎洛邑南郊，前 597 年邲之战大败晋军成就霸业。",
			tags: []string{"霸主", "军事家"},
			aliases: []struct{ val, typ string }{{"熊旅", "given"}, {"熊侣", "given"}, {"芈旅", "given"}},
		},
		{
			key: "wuzixu", name: "伍子胥", polKey: "wu", birthY: -559, deathY: -484,
			bio: "芈姓，伍氏，名员，字子胥。因父兄遇害从楚出奔吴国，辅佐阖闾与孙武前 506 年破楚入郢，终因谏夫差止越被赐死。",
			tags: []string{"军事家", "谋臣"},
			aliases: []struct{ val, typ string }{{"伍员", "given"}, {"子胥", "courtesy"}},
		},
		{
			key: "fanli", name: "范蠡", polKey: "yue", birthY: -536, deathY: -448,
			bio: "助越王勾践生聚教训二十载灭吴复国，功成后泛舟江湖，齐称鸱夷子皮，陶称陶朱公。",
			tags: []string{"谋略家", "商圣"},
			aliases: []struct{ val, typ string }{{"少伯", "courtesy"}, {"陶朱公", "title"}, {"鸱夷子皮", "other"}},
		},
		{
			key: "zichan", name: "子产", polKey: "zheng", birthY: -582, deathY: -522,
			bio: "姬姓，公孙氏，名侨，字子产。执政郑国期间整顿田制、尊重乡校议政，并于前 536 年铸刑书公布成文法。",
			tags: []string{"政治家", "法制先驱"},
			aliases: []struct{ val, typ string }{{"公孙侨", "given"}, {"国侨", "other"}},
		},
	}

	personMap := make(map[string]uuid.UUID, len(personSeeds))
	for _, ps := range personSeeds {
		id := seedID("person:" + ps.key)
		personMap[ps.key] = id
		by := ps.birthY
		dy := ps.deathY
		bKey := ComputeSortKey(HistoricalDate{Year: by, Precision: "year"})
		dKey := ComputeSortKey(HistoricalDate{Year: dy, Precision: "year"})
		bTime := HistoricalDate{Year: by, Precision: "year"}.ToLegacyTime()
		dTime := HistoricalDate{Year: dy, Precision: "year"}.ToLegacyTime()
		polID := polityMap[ps.polKey]
		p := model.TimelinePerson{
			Base:            model.Base{ID: id},
			UserID:          ownerID,
			Name:            ps.name,
			Bio:             ps.bio,
			BirthDate:       &bTime,
			DeathDate:       &dTime,
			BirthYear:       &by,
			BirthPrecision:  "year",
			BirthSortKey:    &bKey,
			DeathYear:       &dy,
			DeathPrecision:  "year",
			DeathSortKey:    &dKey,
			PolityID:        &polID,
			SourcesJSON:     seedSources(srcShiJi, srcZuo),
			Tags:            pq.StringArray(ps.tags),
			IsPublic:        true,
			ProtectionLevel: "open",
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&p).Error; err != nil {
			return err
		}
		for _, al := range ps.aliases {
			pa := model.TimelinePersonAlias{
				Base:      model.Base{ID: seedID("palias:" + ps.key + ":" + al.val)},
				PersonID:  id,
				Alias:     al.val,
				AliasType: al.typ,
			}
			if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&pa).Error; err != nil {
				return err
			}
		}
	}

	// Person manual trajectory stops (Duke Wen's 19-year exile & return + Confucius travels + Wu Zixu)
	type locSeed struct {
		key, personKey, placeName, placeKey, src, note string
		year                                           int
		endYear                                        *int
		lat, lng                                       float64
	}
	locSeeds := []locSeed{
		// 重耳流亡与返晋线路
		{"jw-1", "jinwengong", "蒲城 · 今山西隰县", "", "《左传·僖公五年》", "骊姬之乱后自蒲城北奔", -655, nil, 36.69, 110.94, },
		{"jw-2", "jinwengong", "北狄 · 今晋北陕北一带", "", "《史记·晋世家》", "居狄十二年，娶季隗生伯鯈、叔刘", -654, intPtr(-644), 38.20, 110.95},
		{"jw-3", "jinwengong", "齐国临淄 · 今山东淄博临淄", "linzi", "《左传·僖公二十三年》", "齐桓公妻以齐姜，居齐五年“怀与安，实败名”", -644, intPtr(-639), 36.826, 118.309},
		{"jw-4", "jinwengong", "宋国商丘 · 今河南商丘", "shangqiu", "《史记·晋世家》", "宋襄公赠马二十乘", -639, nil, 34.438, 115.656},
		{"jw-5", "jinwengong", "楚国郢都 · 今湖北荆州", "ying", "《左传·僖公二十三年》", "楚成王礼待，重耳许“若以君灵得反晋国，晋楚治兵遇于中原，其辟君三舍”", -637, nil, 30.435, 112.190},
		{"jw-6", "jinwengong", "秦国雍都 · 今陕西凤翔", "yong", "《史记·晋世家》", "秦穆公纳怀嬴，发兵护送返晋", -637, intPtr(-636), 34.521, 107.396},
		{"jw-7", "jinwengong", "晋国绛都 · 今山西翼城西南", "jiang", "《左传·僖公二十四年》", "二月济河返晋即位为君", -636, nil, 35.720, 111.710},
		// 孔子周游列国路线
		{"kz-1", "kongzi", "鲁国曲阜 · 今山东曲阜", "qufu", "《史记·孔子世家》", "前 497 年去鲁适卫，开始十四年周游", -497, nil, 35.596, 116.991},
		{"kz-2", "kongzi", "卫国帝丘 · 今河南濮阳西南", "zhaoge", "《史记·孔子世家》", "居卫讲学，见南子、去匡过蒲", -496, intPtr(-493), 35.702, 114.996},
		{"kz-3", "kongzi", "宋国商丘 · 今河南商丘", "shangqiu", "《史记·孔子世家》", "微服过宋，遭司马桓魋拔树惊扰", -492, nil, 34.438, 115.656},
		{"kz-4", "kongzi", "陈国宛丘 · 今河南周口淮阳", "", "《史记·孔子世家》", "居陈三年，司城贞子礼敬之", -491, intPtr(-489), 33.732, 114.885},
		{"kz-5", "kongzi", "蔡楚之叶邑 · 今河南叶县南", "", "《论语·微子》", "厄于陈蔡之间绝粮，继至楚叶邑问政叶公", -489, nil, 33.621, 113.356},
		{"kz-6", "kongzi", "卫国返鲁 · 今山东曲阜", "qufu", "《史记·孔子世家》", "季康子迎归，不再仕而删诗书订礼乐", -484, intPtr(-479), 35.596, 116.991},
		// 伍子胥奔吴线路
		{"wzx-1", "wuzixu", "楚国郢都 · 今湖北荆州", "ying", "《史记·伍子胥列传》", "楚平王听费无忌杀伍奢，子胥出奔", -522, nil, 30.435, 112.190},
		{"wzx-2", "wuzixu", "昭关 · 今安徽含山北", "", "《吴越春秋》", "一夜须发尽白，过昭关脱险", -522, nil, 31.760, 118.080},
		{"wzx-3", "wuzixu", "姑苏 · 今江苏苏州", "gusu", "《史记·伍子胥列传》", "进专诸佐公子光即位为阖闾，营建姑苏大城", -515, intPtr(-507), 31.300, 120.619},
	}
	for _, ls := range locSeeds {
		hd := HistoricalDate{Year: ls.year, Precision: "year"}
		tStart := hd.ToLegacyTime()
		var tEnd *time.Time
		var endSort *int64
		if ls.endYear != nil {
			ehd := HistoricalDate{Year: *ls.endYear, Precision: "year"}
			et := ehd.ToLegacyTime()
			tEnd = &et
			ek := ComputeSortKey(ehd)
			endSort = &ek
		}
		var plIDPtr *uuid.UUID
		if ls.placeKey != "" {
			if id, ok := placeMap[ls.placeKey]; ok {
				plIDPtr = &id
			}
		}
		ploc := model.PersonLocation{
			Base:           model.Base{ID: seedID("ploc:" + ls.key)},
			PersonID:       personMap[ls.personKey],
			Date:           tStart,
			EndDate:        tEnd,
			StartYear:      ls.year,
			StartPrecision: "year",
			StartSortKey:   ComputeSortKey(hd),
			EndYear:        ls.endYear,
			EndSortKey:     endSort,
			PlaceName:      ls.placeName,
			PlaceID:        plIDPtr,
			Latitude:       ls.lat,
			Longitude:      ls.lng,
			Source:         ls.src,
			SourcesJSON:    seedSources(map[string]string{"title": ls.src, "source_type": "classical"}),
			Note:           ls.note,
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&ploc).Error; err != nil {
			return err
		}
	}

	// 6. Core Spring & Autumn Events + Causal Links + Participants + Alt Dates
	type evSeed struct {
		key, title, desc, content, cat, placeKey, polKey, calText, srcText string
		startY                                                             int
		startM                                                             *int
		season                                                             string
		endY                                                               *int
		circa                                                              bool
		tags                                                               []string
		people                                                             []struct{ key, role string }
		polities                                                           []struct{ key, role string }
	}
	evSeeds := []evSeed{
		{
			key: "dongqian", title: "周平王东迁洛邑", cat: CategoryPolitics, placeKey: "luoyi", polKey: "zhou",
			startY: -770, calText: "周平王元年", srcText: "《史记·周本纪》",
			desc: "周平王迁都洛邑以避犬戎，东周与春秋时代开启。",
			content: "宗周镐京遭犬戎攻破后，周平王于秦襄公、晋文侯等诸侯护卫下东迁洛邑。自此周室衰微，诸侯争霸序幕拉开。",
			tags: []string{"东周", "都城迁移", "分期起点"},
			polities: []struct{ key, role string }{{"zhou", "迁都主政"}, {"qin", "护驾封侯"}, {"jin", "定乱辅佐"}},
		},
		{
			key: "xuge", title: "繻葛之战", cat: CategoryMilitary, placeKey: "xuge", polKey: "zheng",
			startY: -707, season: "autumn", calText: "鲁桓公五年秋", srcText: "《左传·桓公五年》",
			desc: "郑庄公率阵击溃周桓王三军，射中周王左肩。",
			content: "周桓王夺郑伯政并亲率王师及蔡、卫、陈三国伐郑，郑庄公采用「鱼丽之阵」击败王师，祝聃射中周王左肩。天子威严彻底扫地。",
			tags: []string{"周郑交恶", "车战阵法"},
			polities: []struct{ key, role string }{{"zheng", "胜方"}, {"zhou", "王师败方"}},
		},
		{
			key: "quwo", title: "曲沃代翼（曲沃武公并晋）", cat: CategoryPolitics, placeKey: "jiang", polKey: "jin",
			startY: -679, calText: "周釐王三年（鲁庄公十五年）", srcText: "《左传·庄公十六年》《史记·晋世家》",
			desc: "曲沃武公攻灭翼城晋侯缗，次年获周王策命为晋侯。",
			content: "长达六十余年的晋国曲沃与翼城小宗大宗之争以曲沃获胜告终，晋国自此统一整合，迅猛向中原扩张。",
			tags: []string{"晋国整合", "内战终结"},
			polities: []struct{ key, role string }{{"jin", "政权整合"}},
		},
		{
			key: "jiadao", title: "假道伐虢", cat: CategoryMilitary, placeKey: "yao", polKey: "jin",
			startY: -655, startM: intPtr(12), calText: "晋献公二十二年（鲁僖公五年冬十二月）", srcText: "《左传·僖公五年》",
			desc: "晋献公灭虢兼虞，打通崤函东出通道，同年骊姬之乱迫重耳出奔。",
			content: "晋军借道虞国先后灭掉虢国，旋师顺势灭虞，实现唇亡齿寒之典，完全控制黄河三门峡至崤函险要；同时国内骊姬之乱激化，公子重耳被迫出亡。",
			tags: []string{"骊姬之乱", "兼并", "崤函"},
			people: []struct{ key, role string }{{"jinwengong", "出奔蒲城"}},
			polities: []struct{ key, role string }{{"jin", "发动兼并"}},
		},
		{
			key: "kuiqiu", title: "齐桓公葵丘之盟", cat: CategoryDiplomacy, placeKey: "kuiqiu", polKey: "qi",
			startY: -651, startM: intPtr(9), calText: "鲁僖公九年秋九月", srcText: "《左传·僖公九年》《孟子·告子下》",
			desc: "周襄王派宰孔赐胙，齐桓公九合诸侯之霸业抵达极盛。",
			content: "齐桓公在管仲辅佐下大会诸侯于葵丘，宣布五命盟约，确立「尊王攘夷」的霸主政治秩序。",
			tags: []string{"九合诸侯", "尊王攘夷"},
			people: []struct{ key, role string }{{"qihuangong", "盟主"}, {"guanzhong", "辅相谋划"}},
			polities: []struct{ key, role string }{{"qi", "主盟"}, {"zhou", "王使赐胙"}},
		},
		{
			key: "qinfan_jin", title: "秦穆公纳重耳归晋", cat: CategoryPolitics, placeKey: "jiang", polKey: "jin",
			startY: -636, startM: intPtr(2), calText: "鲁僖公二十四年春二月", srcText: "《左传·僖公二十四年》",
			desc: "流亡十九年的公子重耳得秦军护送渡河归晋即位，是为晋文公。",
			content: "晋文公即位后迅速稳定内政，作三军设六卿，启用狐偃、先轸、赵衰、郤縠等贤臣，晋国霸业瞬间成型。",
			tags: []string{"秦晋之好", "文公霸政"},
			people: []struct{ key, role string }{{"jinwengong", "返国即位"}, {"qinmugong", "发兵护送"}},
			polities: []struct{ key, role string }{{"jin", "新君即位"}, {"qin", "护送复国"}},
		},
		{
			key: "hongshui", title: "宋楚泓水之战", cat: CategoryMilitary, placeKey: "hongshui", polKey: "chu",
			startY: -638, startM: intPtr(11), calText: "鲁僖公二十二年冬十一月己巳朔", srcText: "《左传·僖公二十二年》",
			desc: "宋襄公行陈旧车战古礼大败于楚成王，楚国势力北逼中原。",
			content: "楚人既济而未成列，宋襄公拒司马子鱼趁渡击之策，结果重伤而败。楚成王乘势向宋、齐、郑周边扩张。",
			tags: []string{"战阵变迁", "楚北进"},
			polities: []struct{ key, role string }{{"chu", "胜方"}, {"song", "败方"}},
		},
		{
			key: "chengpu", title: "城濮之战", cat: CategoryMilitary, placeKey: "chengpu", polKey: "jin",
			startY: -632, startM: intPtr(4), calText: "鲁僖公二十八年夏四月己巳", srcText: "《左传·僖公二十八年》",
			desc: "晋齐秦宋联军于城濮退避三舍后设伏大败楚子玉，确立晋文公中原霸主地位。",
			content: "晋文公实践流亡楚国时许下的「退避三舍」之诺，由先轸统筹全局、胥臣蒙马虎皮先溃楚右军，晋军大获全胜，彻底遏制楚国北进锋芒。",
			tags: []string{"退避三舍", "晋楚争霸", "五大决战"},
			people: []struct{ key, role string }{{"jinwengong", "联军统帅"}},
			polities: []struct{ key, role string }{{"jin", "主帅胜方"}, {"chu", "败方"}, {"qi", "助晋参战"}, {"qin", "助晋参战"}, {"song", "待援胜方"}},
		},
		{
			key: "jiantu", title: "践土之盟", cat: CategoryDiplomacy, placeKey: "jiantu", polKey: "jin",
			startY: -632, startM: intPtr(5), calText: "鲁僖公二十八年五月", srcText: "《左传·僖公二十八年》",
			desc: "城濮捷后晋文公于践土筑宫献楚俘，周襄王册命晋侯为诸侯之伯。",
			content: "周王正式赐予晋文公大辂之服、彤弓矢、秬鬯一卣，确认晋国代替齐国执掌中原会盟牛耳。",
			tags: []string{"侯伯册命", "中原秩序"},
			people: []struct{ key, role string }{{"jinwengong", "受命侯伯"}},
			polities: []struct{ key, role string }{{"jin", "新任霸主"}, {"zhou", "王室册命"}, {"lu", "与盟"}, {"qi", "与盟"}, {"song", "与盟"}},
		},
		{
			key: "yaozhan", title: "崤之战", cat: CategoryMilitary, placeKey: "yao", polKey: "jin",
			startY: -627, startM: intPtr(4), calText: "鲁僖公三十三年夏四月辛巳", srcText: "《左传·僖公三十三年》",
			desc: "晋襄公于崤山险谷伏击东征返师之秦军，尽虏孟明视等三帅，秦晋从此世仇。",
			content: "晋文公方卒，秦穆公千里袭郑不成返师过崤。先轸力主乘丧邀击，晋与姜戎大破秦军于崤山，彻底堵死秦国东进中原通道。",
			tags: []string{"秦晋交恶", "伏击战"},
			people: []struct{ key, role string }{{"qinmugong", "发兵败绩悔过"}},
			polities: []struct{ key, role string }{{"jin", "伏击胜方"}, {"qin", "远袭败方"}},
		},
		{
			key: "bi", title: "晋楚邲之战", cat: CategoryMilitary, placeKey: "bi", polKey: "chu",
			startY: -597, startM: intPtr(6), calText: "鲁宣公十二年夏六月", srcText: "《左传·宣公十二年》",
			desc: "楚庄王大败晋荀林父三军，饮马黄河，登临春秋霸主顶峰。",
			content: "晋中军主帅荀林父与副帅先縠指挥分裂，楚庄王乘晋军渡河半渡失序强袭击破，遂使郑、宋等中原诸侯一时屈从荆楚。",
			tags: []string{"一鸣惊人", "问鼎中原", "晋楚争霸"},
			people: []struct{ key, role string }{{"chuzhuangwang", "亲统楚军大胜"}},
			polities: []struct{ key, role string }{{"chu", "胜方"}, {"jin", "败方"}},
		},
		{
			key: "xintian_move", title: "晋迁都新田", cat: CategoryPolitics, placeKey: "xintian", polKey: "jin",
			startY: -585, startM: intPtr(4), calText: "鲁成公六年夏四月丁丑", srcText: "《左传·成公六年》",
			desc: "晋景公采纳韩厥等意见放弃土瘠水浅之故绛，迁都于浍汾交汇之新田（今侯马）。",
			content: "新田地势平阔，有汾浍之利，成为晋国中后期最繁盛的经济政治中心，直至三家分晋前夕。",
			tags: []string{"都城迁移", "考古大遗址"},
			polities: []struct{ key, role string }{{"jin", "迁都"}},
		},
		{
			key: "yanling", title: "鄢陵之战", cat: CategoryMilitary, placeKey: "yanling", polKey: "jin",
			startY: -575, startM: intPtr(6), calText: "鲁成公十六年夏六月甲午晦", srcText: "《左传·成公十六年》",
			desc: "晋厉公与范文子、栾书等败楚郑联军，共王目中流矢，晋国复振中原霸权。",
			content: "此战为晋楚最后一次大规模正面主帅决战，战后楚势再退，至晋悼公时九合诸侯。",
			tags: []string{"晋楚争霸", "复霸转折"},
			polities: []struct{ key, role string }{{"jin", "胜方"}, {"chu", "败方"}},
		},
		{
			key: "kongzi_birth", title: "孔子生于鲁国昌平乡", cat: CategoryCulture, placeKey: "qufu", polKey: "lu",
			startY: -551, calText: "鲁襄公二十二年（《公羊》《谷梁》记二十一年）", srcText: "《史记·孔子世家》",
			desc: "儒家创始人孔子诞辰，日后私人讲学破除「学在官府」垄断。",
			content: "按《史记》载孔子生于鲁襄公二十二年（前 551 年）；《春秋公羊传》《谷梁传》则系于襄公二十一年（前 552 年），并存供考辨。",
			tags: []string{"儒家", "思想启蒙"},
			people: []struct{ key, role string }{{"kongzi", "本人"}},
			polities: []struct{ key, role string }{{"lu", "诞生故国"}},
		},
		{
			key: "mibing", title: "第二次弭兵之会", cat: CategoryDiplomacy, placeKey: "shangqiu", polKey: "song",
			startY: -546, startM: intPtr(7), calText: "鲁襄公二十七年夏七月", srcText: "《左传·襄公二十七年》",
			desc: "宋左师向戌斡旋，晋楚约定平分霸权，中小诸侯同朝晋楚，中原迎来数十年相对休兵。",
			content: "盟会于宋都商丘外郭举行，除齐秦外诸侯皆分承晋楚之贡，晋楚直接争霸由此落幕，政治重心转向各国内部卿大夫兼并与东南吴越。",
			tags: []string{"和平盟约", "多极平衡"},
			polities: []struct{ key, role string }{{"song", "居中倡盟"}, {"jin", "北方霸主"}, {"chu", "南方霸主"}},
		},
		{
			key: "zichan_law", title: "郑国子产铸刑书", cat: CategoryPolitics, placeKey: "xinzheng", polKey: "zheng",
			startY: -536, startM: intPtr(3), calText: "鲁昭公六年三月", srcText: "《左传·昭公六年》",
			desc: "郑执政子产将刑法条文铸于鼎器颁布全国，为中国成文法公开化之始。",
			content: "晋大夫叔向致书劝阻，称民知争端而弃礼，子产复书「吾以救世也」坚持变法。",
			tags: []string{"成文法", "法治变革", "礼法之争"},
			people: []struct{ key, role string }{{"zichan", "主持改革"}},
			polities: []struct{ key, role string }{{"zheng", "变法实行"}},
		},
		{
			key: "boju", title: "吴楚柏举之战（伍子胥入郢）", cat: CategoryMilitary, placeKey: "boju", polKey: "wu",
			startY: -506, startM: intPtr(11), calText: "鲁定公四年冬十一月庚午", srcText: "《左传·定公四年》《史记·伍子胥列传》",
			desc: "吴王阖闾采伍子胥、孙武谋策以少胜多五战破楚入郢，秦哀公出师申包胥救楚。",
			content: "吴军绕大别山迂回奇袭楚军侧背，一举攻陷楚国数百年故都郢都，南中国政治版图剧变。",
			tags: []string{"奇袭奔袭", "兵法实践"},
			people: []struct{ key, role string }{{"wuzixu", "谋划伐楚主将"}},
			polities: []struct{ key, role string }{{"wu", "长驱胜方"}, {"chu", "破国后秦助复国"}, {"qin", "申包胥乞师出援"}},
		},
		{
			key: "kongzi_travel", title: "孔子周游列国", cat: CategoryCulture, placeKey: "zhaoge", polKey: "lu",
			startY: -497, endY: intPtr(-484), calText: "鲁定公十三年至鲁哀公十一年", srcText: "《史记·孔子世家》",
			desc: "孔子携弟子历游卫、宋、陈、蔡、楚叶十四年，虽道不行于诸侯而儒学由此广传天下。",
			content: "在列国乱世奔波中形成完整仁政礼义体系，前 484 年返鲁专注整理古籍与育才。",
			tags: []string{"思想传播", "教育史"},
			people: []struct{ key, role string }{{"kongzi", "核心人物"}},
			polities: []struct{ key, role string }{{"lu", "起讫故国"}, {"wei_state", "留居最长"}, {"chu", "叶邑论政"}},
		},
		{
			key: "huangchi", title: "吴王夫差黄池之会", cat: CategoryDiplomacy, placeKey: "huangchi", polKey: "wu",
			startY: -482, startM: intPtr(7), calText: "鲁哀公十三年夏七月", srcText: "《左传·哀公十三年》《国语·吴语》",
			desc: "吴王夫差开邗沟北上与晋定公争长黄池，恰在此时越王勾践袭破吴都姑苏。",
			content: "夫差外强中干虚张声势以先晋盟，旋即急归救越乱，吴国由盛转衰。",
			tags: []string{"邗沟运河", "吴越争霸"},
			polities: []struct{ key, role string }{{"wu", "北上争长"}, {"jin", "同会争盟"}, {"yue", "乘虚袭吴"}},
		},
		{
			key: "yue_annex_wu", title: "越灭吴称霸东南", cat: CategoryMilitary, placeKey: "gusu", polKey: "yue",
			startY: -473, startM: intPtr(11), calText: "鲁哀公二十二年冬十一月丁卯", srcText: "《左传·哀公二十二年》《史记·越王勾践世家》",
			desc: "勾践苦心十年生聚十年教训，攻围姑苏三载破吴，夫差自刎，越王北渡淮河会诸侯于徐州。",
			content: "范蠡灭吴后即激流勇退，勾践成为春秋尾声最后一位公认霸主。",
			tags: []string{"卧薪尝胆", "政权更替"},
			people: []struct{ key, role string }{{"fanli", "功成谋退"}},
			polities: []struct{ key, role string }{{"yue", "胜灭吴国"}, {"wu", "亡国"}},
		},
		{
			key: "jinyang_battle", title: "晋阳之战（韩赵魏灭智氏）", cat: CategoryMilitary, placeKey: "jinyang", polKey: "zhao",
			startY: -453, startM: intPtr(3), calText: "周贞定王十六年", srcText: "《史记·赵世家》《战国策·赵策一》",
			desc: "智伯瑶率韩魏水灌晋阳三年，赵襄子张孟谈游说韩魏夜决堤倒灌灭智，晋地实质三分。",
			content: "智氏覆灭标志着晋国公室彻底虚君化与六卿兼并终结，韩、赵、魏疆域自此成型。",
			tags: []string{"三家分晋", "水攻战例"},
			polities: []struct{ key, role string }{{"zhao", "守成反击"}, {"wei", "倒戈参盟"}, {"han", "倒戈参盟"}, {"jin", "名义宗国"}},
		},
		{
			key: "sanjiafenjin", title: "三家分晋（初命韩赵魏为诸侯）", cat: CategoryPolitics, placeKey: "luoyi", polKey: "zhou",
			startY: -403, calText: "周威烈王二十三年", srcText: "《资治通鉴》卷一·《史记·周本纪》",
			desc: "周威烈王正式册命晋大夫魏斯、赵籍、韩虔为诸侯，春秋结束、战国格局全面定型。",
			content: "司马光《资治通鉴》即始于前 403 年，且本系统前 403 年疆域图景由此与战国各年编年地图无缝对接。",
			tags: []string{"春秋战国分界", "通鉴起点", "三家分晋"},
			polities: []struct{ key, role string }{{"zhou", "天子册命"}, {"wei", "立侯"}, {"zhao", "立侯"}, {"han", "立侯"}, {"jin", "分拆"}},
		},
	}

	eventMap := make(map[string]uuid.UUID, len(evSeeds))
	for _, es := range evSeeds {
		evID := seedID("event:" + es.key)
		eventMap[es.key] = evID
		hdStart := HistoricalDate{
			Year: es.startY, Month: es.startM, Season: es.season, Circa: es.circa, CalendarText: es.calText,
		}
		_ = hdStart.Normalize()
		evDate := hdStart.ToLegacyTime()

		var endTime *time.Time
		var endSort *int64
		var endPrec string
		if es.endY != nil {
			hdEnd := HistoricalDate{Year: *es.endY, Precision: "year"}
			_ = hdEnd.Normalize()
			t := hdEnd.ToLegacyTime()
			endTime = &t
			k := ComputeSortKey(hdEnd)
			endSort = &k
			endPrec = hdEnd.Precision
		}

		// Resolve place & coordinates
		var plIDPtr *uuid.UUID
		var polIDPtr *uuid.UUID
		var latPtr, lngPtr *float64
		locLabel := ""
		if pid, ok := placeMap[es.placeKey]; ok {
			plIDPtr = &pid
			for _, ps := range placeSeeds {
				if ps.key == es.placeKey {
					locLabel = ps.name + " · 今" + ps.modern
					latPtr = floatPtr(ps.lat)
					lngPtr = floatPtr(ps.lng)
					break
				}
			}
		}
		if polID, ok := polityMap[es.polKey]; ok {
			polIDPtr = &polID
		}

		ev := model.TimelineEvent{
			Base:              model.Base{ID: evID},
			UserID:            ownerID,
			Title:             es.title,
			Description:       es.desc,
			Content:           es.content,
			EventDate:         evDate,
			EndDate:           endTime,
			StartYear:         hdStart.Year,
			StartMonth:        hdStart.Month,
			StartSeason:       hdStart.Season,
			StartPrecision:    hdStart.Precision,
			StartCirca:        hdStart.Circa,
			StartCalendarText: hdStart.CalendarText,
			StartSortKey:      ComputeSortKey(hdStart),
			EndYear:           es.endY,
			EndPrecision:      endPrec,
			EndSortKey:        endSort,
			Location:          locLabel,
			PlaceID:           plIDPtr,
			PolityID:          polIDPtr,
			Latitude:          latPtr,
			Longitude:         lngPtr,
			Source:            es.srcText,
			SourcesJSON:       seedSources(map[string]string{"title": es.srcText, "source_type": "classical"}),
			Category:          es.cat,
			Tags:              pq.StringArray(es.tags),
			IsPublic:          true,
			ProtectionLevel:   "open",
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&ev).Error; err != nil {
			return err
		}

		for _, pp := range es.people {
			if pid, ok := personMap[pp.key]; ok {
				part := model.TimelineEventParticipant{
					Base:            model.Base{ID: seedID("epart:person:" + es.key + ":" + pp.key)},
					EventID:         evID,
					ParticipantKind: "person",
					ParticipantID:   pid,
					Role:            pp.role,
				}
				if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&part).Error; err != nil {
					return err
				}
			}
		}
		for _, polp := range es.polities {
			if polID, ok := polityMap[polp.key]; ok {
				part := model.TimelineEventParticipant{
					Base:            model.Base{ID: seedID("epart:polity:" + es.key + ":" + polp.key)},
					EventID:         evID,
					ParticipantKind: "polity",
					ParticipantID:   polID,
					Role:            polp.role,
				}
				if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&part).Error; err != nil {
					return err
				}
			}
		}
	}

	// Alternative date example: Confucius birth -552 (Gongyang/Guliang)
	if evID, ok := eventMap["kongzi_birth"]; ok {
		alt := model.TimelineAlternativeDate{
			Base:           model.Base{ID: seedID("alt:kongzi_birth:gongyang")},
			TargetKind:     "event",
			TargetID:       evID,
			Label:          "《公羊传》《谷梁传》说",
			StartYear:      -552,
			StartPrecision: "year",
			CalendarText:   "鲁襄公二十一年",
			SourcesJSON:    seedSources(map[string]string{"title": "《春秋公羊传·襄公二十一年》", "source_type": "classical"}),
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&alt).Error; err != nil {
			return err
		}
	}

	// Causal & Predecessor Links
	type relSeed struct {
		src, dst, typ, desc string
	}
	relSeeds := []relSeed{
		{"dongqian", "xuge", "precedes", "王室东迁衰落引发郑王室分权破裂"},
		{"quwo", "jiadao", "precedes", "晋国统一后随即外拓崤函南通道"},
		{"jiadao", "qinfan_jin", "triggers", "骊姬之乱致重耳长期流亡终由秦国护归"},
		{"hongshui", "chengpu", "precedes", "楚成王北压中原迫使宋卫与晋合兵抗楚"},
		{"qinfan_jin", "chengpu", "causes", "重耳整顿六卿并兑现“退避三舍”诺言定鼎城濮"},
		{"chengpu", "jiantu", "triggers", "城濮捷后周襄王即于践土册命晋文公为伯"},
		{"jiantu", "yaozhan", "precedes", "文公卒后秦穆公图东扩与晋军交锋崤山"},
		{"chengpu", "bi", "precedes", "晋楚争霸进入第二回合，楚庄王邲地大雪前耻"},
		{"bi", "xintian_move", "precedes", "邲败及国内政局促使晋国东移迁都新田"},
		{"bi", "yanling", "precedes", "楚与晋在中原的再次决战"},
		{"yanling", "mibing", "causes", "晋楚势均力敌后转向两次弭兵达成长期平衡"},
		{"boju", "huangchi", "precedes", "入郢奠定吴国霸势，夫差随后北上黄池争长"},
		{"huangchi", "yue_annex_wu", "causes", "夫差倾力北上会盟致吴都空虚，终为越所并"},
		{"xintian_move", "jinyang_battle", "precedes", "迁新田后六卿势力膨胀，演变为晋阳灭智决战"},
		{"jinyang_battle", "sanjiafenjin", "causes", "灭智之后韩赵魏三分晋地，至前 403 年正式立侯"},
	}
	for _, rs := range relSeeds {
		sID, sOk := eventMap[rs.src]
		dID, dOk := eventMap[rs.dst]
		if !sOk || !dOk {
			continue
		}
		rel := model.TimelineEventRelation{
			Base:          model.Base{ID: seedID("rel:" + rs.src + ":" + rs.dst)},
			UserID:        ownerID,
			SourceEventID: sID,
			TargetEventID: dID,
			RelationType:  rs.typ,
			Description:   rs.desc,
			SourcesJSON:   seedSources(srcZuo, srcShiJi),
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&rel).Error; err != nil {
			return err
		}
	}

	// 7. Featured Curated Collection: 春秋霸政与列国变局（前770—前403）
	colID := seedID("collection:spring-autumn")
	yMin := -770
	yMax := -403
	col := model.TimelineCollection{
		Base:            model.Base{ID: colID},
		UserID:          ownerID,
		Slug:            "spring-autumn-hegemony",
		Title:           "春秋霸政与列国变局（前770—前403）",
		Subtitle:        "从平王东迁到三家分晋的东周三百六十余年多轨全景",
		Summary:         "精选周室会盟、晋楚百年争霸、吴越更迭以及制度思想变革四条对照轨道，辅以晋文公生平时间标尺，系统还原春秋转向战国的核心节点。",
		CoverYearStart:  &yMin,
		CoverYearEnd:    &yMax,
		DefaultViewMode: "lanes",
		Featured:        true,
		SourcesJSON:     seedSources(srcZuo, srcShiJi),
		ProtectionLevel: "open",
	}
	if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&col).Error; err != nil {
		return err
	}

	track1ID := seedID("track:spring-autumn:zhou")
	track2ID := seedID("track:spring-autumn:jin")
	track3ID := seedID("track:spring-autumn:person-jinwen")
	track4ID := seedID("track:spring-autumn:chu-wu")
	track5ID := seedID("track:spring-autumn:culture")

	jinPolID := polityMap["jin"]
	jinWenPersonID := personMap["jinwengong"]

	tracks := []model.TimelineCollectionTrack{
		{
			Base:         model.Base{ID: track1ID},
			CollectionID: colID,
			Title:        "王室兴衰与礼制会盟",
			TrackKind:    "manual",
			ColorHex:     "#b4842a",
			SortOrder:    1,
		},
		{
			Base:         model.Base{ID: track2ID},
			CollectionID: colID,
			Title:        "晋国霸业与三家分晋",
			TrackKind:    "dynamic",
			PolityID:     &jinPolID,
			ColorHex:     "#7a3e65",
			FilterJSON:   seedJSON(map[string]any{"polity_id": jinPolID, "year_start": -770, "year_end": -403}),
			SortOrder:    2,
		},
		{
			Base:         model.Base{ID: track3ID},
			CollectionID: colID,
			Title:        "晋文公生平轨（年龄标尺）",
			TrackKind:    "person",
			PersonID:     &jinWenPersonID,
			ColorHex:     "#2563eb",
			FilterJSON:   seedJSON(map[string]any{"person_id": jinWenPersonID}),
			SortOrder:    3,
		},
		{
			Base:         model.Base{ID: track4ID},
			CollectionID: colID,
			Title:        "楚国北进与吴越争霸",
			TrackKind:    "manual",
			ColorHex:     "#a64438",
			SortOrder:    4,
		},
		{
			Base:         model.Base{ID: track5ID},
			CollectionID: colID,
			Title:        "礼法革新与百家萌芽",
			TrackKind:    "manual",
			ColorHex:     "#2f7671",
			SortOrder:    5,
		},
	}
	for _, tr := range tracks {
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&tr).Error; err != nil {
			return err
		}
	}

	type itemSeed struct {
		trackID uuid.UUID
		evKey   string
		note    string
		order   int
	}
	itemSeeds := []itemSeed{
		{track1ID, "dongqian", "东周王城确立，霸政时代启幕", 1},
		{track1ID, "xuge", "周王权威首次正面折戟于诸侯战阵", 2},
		{track1ID, "kuiqiu", "齐桓公九合诸侯鼎盛会盟", 3},
		{track1ID, "jiantu", "周襄王册命晋文公，霸权易主", 4},
		{track1ID, "mibing", "晋楚平分霸权，休兵数十载", 5},
		{track1ID, "sanjiafenjin", "《资治通鉴》起点：三家分晋正式入列诸侯", 6},

		{track4ID, "hongshui", "楚成王胜宋，北进兵锋显露", 1},
		{track4ID, "bi", "楚庄王邲地称霸，饮马黄河", 2},
		{track4ID, "boju", "吴国伍子胥、孙武奇袭破郢", 3},
		{track4ID, "huangchi", "夫差北上争长而国都受袭", 4},
		{track4ID, "yue_annex_wu", "越王勾践十年生聚灭吴争霸", 5},

		{track5ID, "kongzi_birth", "孔丘生于鲁，开创平民私人讲学", 1},
		{track5ID, "zichan_law", "中国首次公开成文法典于刑鼎", 2},
		{track5ID, "kongzi_travel", "十四载列国奔波奠基儒家仁礼学说", 3},
	}
	for _, is := range itemSeeds {
		evID, ok := eventMap[is.evKey]
		if !ok {
			continue
		}
		item := model.TimelineCollectionItem{
			Base:         model.Base{ID: seedID("citem:" + is.trackID.String() + ":" + is.evKey)},
			CollectionID: colID,
			TrackID:      is.trackID,
			EventID:      evID,
			CuratorNote:  strings.TrimSpace(is.note),
			SortOrder:    is.order,
		}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&item).Error; err != nil {
			return err
		}
	}

	return nil
}
