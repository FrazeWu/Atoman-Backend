package searchtext

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestTermsPreservesLiteralsAndSplitsWhitespace(t *testing.T) {
	require.Equal(t, []string{"中国", "社保"}, Terms("  中国\u3000社保  中国 "))
	require.Equal(t, []string{"50%_test"}, Terms("50%_test"))
	require.Equal(t, []string{"a", "b", "c", "d", "e", "f"}, Terms("a b c d e f g h"))
	require.Nil(t, Terms("   "))
}

func TestCJKFallbackTerms(t *testing.T) {
	require.Equal(t, []string{"商业", "玩法"}, CJKFallbackTerms("商业玩法"))
	require.Equal(t, []string{"中国", "社保"}, CJKFallbackTerms("中国社保"))
	require.Equal(t, []string{"孔子", "鲁国"}, CJKFallbackTerms("孔子和鲁国"))
	require.Equal(t, []string{"三体", "地球", "往事"}, CJKFallbackTerms("三体地球往事"))
	require.Nil(t, CJKFallbackTerms("中国 社保"))
	require.Nil(t, CJKFallbackTerms("周乘宇"))
	require.Nil(t, CJKFallbackTerms("50%中文"))
	require.Nil(t, CJKFallbackTerms("hello world"))
}

func TestScoreHitPrefersExactTitleAndMultiTermTitle(t *testing.T) {
	require.Greater(t,
		ScoreHit("周乘宇", "周乘宇", "", ""),
		ScoreHit("周乘宇", "黄人至上", "周乘宇", ""),
	)
	require.Greater(t,
		ScoreHit("庞氏骗局", "中国社保为什么不是庞氏骗局", "yo", ""),
		ScoreHit("庞氏骗局", "本周新闻速递", "RSS", "有人提到庞氏骗局"),
	)
	require.Greater(t,
		ScoreHit("中国 社保", "中国社保为什么不是庞氏骗局", "", ""),
		ScoreHit("中国 社保", "周报", "作者", "关于中国与社保的讨论"),
	)
	require.Greater(t,
		ScoreHit("商业玩法", "商业与玩法", "周乘宇", ""),
		ScoreHit("商业玩法", "其他专辑", "周乘宇", "无关"),
	)
	require.Equal(t,
		ScoreHit("三体", "三体", "", ""),
		ScoreHit("三体", "三体", "", ""),
	)
}

func TestExtractSnippetCentersOnMultiTermMatch(t *testing.T) {
	prefix := "这是一段非常非常长的前导背景介绍文字，用来把真正匹配的关键词推到很靠后的位置。" +
		"继续填充一些无关紧要的说明信息确保字符数超过摘要窗口长度。" +
		"继续填充更多前导文字确保一定会被截取摘要窗口。"
	text := prefix + "后来作者讨论了中国以及社保制度的长期可持续性。" + "再补充一段结尾文字。"
	snippet := ExtractSnippet(text, "中国 社保", 60, "…")
	require.Contains(t, snippet, "中国")
	require.Contains(t, snippet, "社保")
	require.True(t, len([]rune(snippet)) <= 62)

	fallbackSnippet := ExtractSnippet(prefix+"这里提到了商业与玩法的创作灵感。"+prefix, "商业玩法", 60, "…")
	require.Contains(t, fallbackSnippet, "商业")
}
