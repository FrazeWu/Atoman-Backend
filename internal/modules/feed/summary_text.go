package feed

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// summaryParagraph 是正文中的一个编号段落。
type summaryParagraph struct {
	ID   int
	Text string
}

const (
	summaryMinRunes      = 200
	summaryMaxInputRunes = 24000
	summaryAnchorRunes   = 60
)

var summaryBlockTags = map[string]bool{
	"p": true, "li": true, "h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"blockquote": true, "pre": true, "figcaption": true, "td": true, "th": true, "dd": true, "dt": true,
}

var summarySkipTags = map[string]bool{"script": true, "style": true, "noscript": true, "template": true}

// extractSummaryParagraphs 把 HTML 转成按顺序编号的纯文本段落（编号从 1 开始）。
// 总长度超过上限后截断。
func extractSummaryParagraphs(rawHTML string) []summaryParagraph {
	root, err := html.Parse(strings.NewReader(rawHTML))
	if err != nil {
		return nil
	}
	var out []summaryParagraph
	total := 0
	var walk func(n *html.Node) bool
	walk = func(n *html.Node) bool {
		if n.Type == html.ElementNode {
			if summarySkipTags[n.Data] {
				return true
			}
			if summaryBlockTags[n.Data] {
				text := normalizeSummaryText(nodeText(n))
				if text != "" {
					total += utf8.RuneCountInString(text)
					out = append(out, summaryParagraph{ID: len(out) + 1, Text: text})
					return total < summaryMaxInputRunes
				}
				return true
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if !walk(c) {
				return false
			}
		}
		return true
	}
	walk(root)
	if len(out) == 0 {
		// 没有块级标签时，整体当作一个段落。
		if text := normalizeSummaryText(nodeText(root)); text != "" {
			out = append(out, summaryParagraph{ID: 1, Text: truncateRunes(text, summaryMaxInputRunes)})
		}
	}
	return out
}

func nodeText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && summarySkipTags[n.Data] {
			return
		}
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

func normalizeSummaryText(s string) string { return strings.Join(strings.Fields(s), " ") }

func truncateRunes(s string, limit int) string {
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	return string([]rune(s)[:limit])
}

func summaryTotalRunes(paragraphs []summaryParagraph) int {
	total := 0
	for _, p := range paragraphs {
		total += utf8.RuneCountInString(p.Text)
	}
	return total
}

// summarySourceHash 由段落文本计算；正文变化后旧摘要自然失效。
func summarySourceHash(paragraphs []summaryParagraph) string {
	h := sha256.New()
	for _, p := range paragraphs {
		h.Write([]byte(p.Text))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}
