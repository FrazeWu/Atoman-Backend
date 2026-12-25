package main

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestExtractShuowenAndKangxiGloss(t *testing.T) {
	require.Equal(t, "卜問也。从卜，貝以爲贄。", extractShuowenGloss("卜問也。从卜，貝以爲贄。"))
	require.Equal(t, "闕也。大陰之精。", extractShuowenGloss("闕也。大陰之精。象形。凡月之屬皆从月。"))

	kxSample := "《康熙字典》〈辰集下〉【止字部】頁576第16\ueab1\ueab1【廣韻】古文前字。\ueab1【說文】从止在舟上。"
	require.Equal(t, "从止在舟上。", extractKangxiGloss(kxSample))

	kxYuPian := "《康熙字典》〈酉集下〉【酉字部】頁1281第11\ueab1\ueab1【廣韻】【集韻】於琰切，音黶。與檿同。\ueab1【史記】其篚酓絲。"
	require.Equal(t, "與檿同。", extractKangxiGloss(kxYuPian))
}

func TestResolveCharPriorityAndLicenseFiltering(t *testing.T) {
	sw := map[string]shuowenItem{
		"貞": {E: "卜問也。从卜。", P: "zhēn", F: "陟盈切", R: "卜", V: "03", MC: "trjeng", Pos: "梗開三平清知", OC: "*treŋ", OCSrc: "bzd"},
		"江": {E: "水出蜀湔氏徼外。", P: "jiāng", OC: "*kˤroŋ", OCSrc: "bs"},
	}
	kx := map[string]string{
		"滳": "《康熙字典》〈巳集上〉【水字部】頁644第02\ueab1\ueab1【集韻】尸羊切，音商。水名。",
	}
	u := unihanData{
		def:      map[string]string{"鎷": "chemical element"},
		mandarin: map[string]string{"滳": "shāng", "鎷": "mǎ"},
		trad:     map[string][]string{"贞": {"貞"}},
		simp:     map[string][]string{},
		zvar:     map[string][]string{},
	}

	// bzd Old Chinese must be omitted; Apache-2.0 Shuowen + PHONO-ML kept
	zhen, ok := resolveChar("貞", sw, nil, kx, u)
	require.True(t, ok)
	require.Equal(t, "shuowen", zhen.Source)
	require.Equal(t, "Apache-2.0", zhen.License)
	require.Equal(t, "", zhen.OldChinese)
	require.Equal(t, "trjeng", zhen.MiddleChinese)

	// Baxter-Sagart (CC BY 4.0) Old Chinese allowed
	jiang, ok := resolveChar("江", sw, nil, kx, u)
	require.True(t, ok)
	require.Equal(t, "*kˤroŋ", jiang.OldChinese)

	// Simplified -> Traditional variant resolves cleanly
	zhenSimp, ok := resolveChar("贞", sw, nil, kx, u)
	require.True(t, ok)
	require.Equal(t, "貞", zhenSimp.VariantOf)

	// Missing Shuowen falls back to Kangxi (CC0-1.0)
	shang, ok := resolveChar("滳", sw, nil, kx, u)
	require.True(t, ok)
	require.Equal(t, "kangxi", shang.Source)
	require.Equal(t, "CC0-1.0", shang.License)
	require.Equal(t, "水名。", shang.Gloss)

	// Missing both falls back to Unihan (Unicode-3.0)
	ma, ok := resolveChar("鎷", sw, nil, kx, u)
	require.True(t, ok)
	require.Equal(t, "unihan", ma.Source)
	require.Equal(t, "Unicode-3.0", ma.License)
	require.Equal(t, "chemical element", ma.Gloss)

	// Kangxi 【說文】 quotation promotes source to shuowen (CC0-1.0)
	kxWithSW := map[string]string{
		"尤": "《康熙字典》〈寅集上〉【尢字部】頁298第03\ueab1\ueab1【唐韻】羽求切。\ueab1【說文】尤，異也。从乙又聲。\ueab1【徐曰】乙欲出而見閡。",
	}
	you, ok := resolveChar("尤", sw, nil, kxWithSW, u)
	require.True(t, ok)
	require.Equal(t, "shuowen", you.Source)
	require.Equal(t, "CC0-1.0", you.License)
	require.Equal(t, "尤，異也。", you.Gloss)
	require.Equal(t, "尤，異也。从乙又聲。", you.FullText)
}
