package oracle

import (
	"archive/zip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

type ExportPackage struct {
	Scope       string `json:"scope"`
	Title       string `json:"title"`
	Description string `json:"description"`
	Filename    string `json:"filename"`
	SizeBytes   int64  `json:"size_bytes,omitempty"`
	Available   bool   `json:"available"`
}

var archiveExportSpecs = map[string]struct {
	rel         string
	filename    string
	title       string
	description string
}{
	"rubbing": {
		rel:         "OBIMD/rubbing.zip",
		filename:    "oracle-obimd-rubbing.zip",
		title:       "OBIMD 拓片原图包",
		description: "包含 OBIMD 整版甲骨拓片原始图像",
	},
	"facsimile": {
		rel:         "OBIMD/facsimile.zip",
		filename:    "oracle-obimd-facsimile.zip",
		title:       "OBIMD 摹本原图包",
		description: "包含 OBIMD 整版甲骨摹本原始图像",
	},
	"hust": {
		rel:         "HUST-OBC/HUST-OBC.zip",
		filename:    "oracle-hust-obc.zip",
		title:       "HUST-OBC 字形图包",
		description: "包含 HUST-OBC 单字甲骨字形图像",
	},
}

var exportSlots = make(chan struct{}, 2)

func (s *Service) ExportPackages() []ExportPackage {
	out := []ExportPackage{
		{
			Scope:       "metadata",
			Title:       "全库索引与释文",
			Description: "字形条目、甲片索引与卜辞参考释文（JSONL ZIP）",
			Filename:    "oracle-corpus-metadata.zip",
			Available:   s.db != nil,
		},
	}
	for _, scope := range []string{"rubbing", "facsimile", "hust"} {
		spec := archiveExportSpecs[scope]
		pkg := ExportPackage{
			Scope:       scope,
			Title:       spec.title,
			Description: spec.description,
			Filename:    spec.filename,
		}
		if s.assets != nil && s.assets.root != "" {
			full := filepath.Join(s.assets.root, spec.rel)
			if st, err := os.Stat(full); err == nil && st.Mode().IsRegular() {
				pkg.SizeBytes = st.Size()
				pkg.Available = true
			}
		}
		out = append(out, pkg)
	}
	return out
}

func (s *Service) OpenArchiveExport(scope string) (*os.File, os.FileInfo, string, error) {
	spec, ok := archiveExportSpecs[scope]
	if !ok {
		return nil, nil, "", invalid("下载范围无效")
	}
	if s.assets == nil || s.assets.root == "" {
		return nil, nil, "", missing()
	}
	cleanRoot := filepath.Clean(s.assets.root)
	target := filepath.Clean(filepath.Join(cleanRoot, spec.rel))
	if !strings.HasPrefix(target, cleanRoot+string(os.PathSeparator)) {
		return nil, nil, "", missing()
	}
	f, err := os.Open(target)
	if err != nil {
		return nil, nil, "", missing()
	}
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		_ = f.Close()
		return nil, nil, "", missing()
	}
	return f, st, spec.filename, nil
}

func (s *Service) WriteMetadataExport(ctx context.Context, w io.Writer) error {
	zw := zip.NewWriter(w)
	defer zw.Close()

	readme, err := zw.Create("README.txt")
	if err != nil {
		return err
	}
	_, _ = io.WriteString(readme, "Atoman 甲骨文全库索引与释文导出\n\n"+
		"- entries.jsonl: 全库字形条目（37,976 条，含来源、分类、参考对应字、频次）\n"+
		"- plates.jsonl: 全库甲片索引（10,077 块，含著录号与是否含摹本）\n"+
		"- inscriptions.jsonl: 卜辞序列与参考释文（21,941 条）\n\n"+
		"语料来源：HUST-OBC、OBIMD。\n"+
		"说明：参考标注仅作学习与检索辅助，不代表定论考释。\n")

	if err := s.writeEntriesJSONL(ctx, zw); err != nil {
		return err
	}
	if err := s.writePlatesJSONL(ctx, zw); err != nil {
		return err
	}
	if err := s.writeInscriptionsJSONL(ctx, zw); err != nil {
		return err
	}
	return zw.Close()
}

func (s *Service) writeEntriesJSONL(ctx context.Context, zw *zip.Writer) error {
	fw, err := zw.Create("entries.jsonl")
	if err != nil {
		return err
	}
	enc := json.NewEncoder(fw)
	enc.SetEscapeHTML(false)
	const batch = 1000
	for offset := 0; ; offset += batch {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var rows []Entry
		if err := s.db.WithContext(ctx).Model(&Entry{}).Order("id ASC").Limit(batch).Offset(offset).Find(&rows).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			break
		}
		for i := range rows {
			rows[i].decode()
			if err := enc.Encode(rows[i]); err != nil {
				return err
			}
		}
		if len(rows) < batch {
			break
		}
	}
	return nil
}

func (s *Service) writePlatesJSONL(ctx context.Context, zw *zip.Writer) error {
	fw, err := zw.Create("plates.jsonl")
	if err != nil {
		return err
	}
	enc := json.NewEncoder(fw)
	enc.SetEscapeHTML(false)
	type plateExport struct {
		DocumentID   string `json:"document_id"`
		RubbingName  string `json:"rubbing_name"`
		HasFacsimile bool   `json:"has_facsimile"`
	}
	const batch = 1000
	for offset := 0; ; offset += batch {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var docs []docRow
		if err := s.db.WithContext(ctx).Table("oracle_documents").
			Select("document_id, rubbing_name, facsimile_path").
			Order("document_id ASC").
			Limit(batch).Offset(offset).
			Scan(&docs).Error; err != nil {
			return err
		}
		if len(docs) == 0 {
			break
		}
		for _, d := range docs {
			if err := enc.Encode(plateExport{
				DocumentID:   d.DocumentID,
				RubbingName:  d.RubbingName,
				HasFacsimile: d.FacsimilePath != "",
			}); err != nil {
				return err
			}
		}
		if len(docs) < batch {
			break
		}
	}
	return nil
}

func (s *Service) writeInscriptionsJSONL(ctx context.Context, zw *zip.Writer) error {
	fw, err := zw.Create("inscriptions.jsonl")
	if err != nil {
		return err
	}
	enc := json.NewEncoder(fw)
	enc.SetEscapeHTML(false)
	type sentRow struct {
		SentenceID    string
		DocumentID    string
		GroupCategory string
		TokenCount    int
	}
	type tokRow struct {
		SentenceID    string
		ReferenceJSON string
	}
	type insExport struct {
		SentenceID    string   `json:"sentence_id"`
		DocumentID    string   `json:"document_id"`
		GroupCategory string   `json:"group_category"`
		TokenCount    int      `json:"token_count"`
		Tokens        []string `json:"tokens"`
	}
	const batch = 500
	for offset := 0; ; offset += batch {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var sents []sentRow
		if err := s.db.WithContext(ctx).Table("oracle_sentences").
			Select("sentence_id, document_id, group_category, token_count").
			Order("sentence_id ASC").
			Limit(batch).Offset(offset).
			Find(&sents).Error; err != nil {
			return err
		}
		if len(sents) == 0 {
			break
		}
		sids := make([]string, 0, len(sents))
		for _, st := range sents {
			sids = append(sids, st.SentenceID)
		}
		var toks []tokRow
		_ = s.db.WithContext(ctx).Table("oracle_tokens").
			Select("sentence_id, reference_json").
			Where("sentence_id IN ?", sids).
			Order("sentence_id ASC, order_number ASC, token_index ASC").
			Find(&toks).Error
		grouped := make(map[string][]string, len(sents))
		for _, tk := range toks {
			var refs []string
			_ = json.Unmarshal([]byte(tk.ReferenceJSON), &refs)
			glyph := "？"
			if len(refs) > 0 && refs[0] != "" {
				glyph = refs[0]
			}
			grouped[tk.SentenceID] = append(grouped[tk.SentenceID], glyph)
		}
		for _, st := range sents {
			chars := grouped[st.SentenceID]
			if chars == nil {
				chars = []string{}
			}
			if err := enc.Encode(insExport{
				SentenceID:    st.SentenceID,
				DocumentID:    st.DocumentID,
				GroupCategory: st.GroupCategory,
				TokenCount:    st.TokenCount,
				Tokens:        chars,
			}); err != nil {
				return err
			}
		}
		if len(sents) < batch {
			break
		}
	}
	return nil
}

func serveOracleExport(w http.ResponseWriter, r *http.Request, s *Service, scope string) {
	if scope == "" {
		scope = "metadata"
	}
	select {
	case exportSlots <- struct{}{}:
		defer func() { <-exportSlots }()
	default:
		http.Error(w, "当前下载人数较多，请稍后重试", http.StatusTooManyRequests)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")

	if scope == "metadata" {
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", `attachment; filename="oracle-corpus-metadata.zip"`)
		_ = s.WriteMetadataExport(r.Context(), w)
		return
	}
	f, st, filename, err := s.OpenArchiveExport(scope)
	if err != nil {
		http.Error(w, "下载包不存在或无效", http.StatusNotFound)
		return
	}
	defer f.Close()
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)
	http.ServeContent(w, r, filename, st.ModTime(), f)
}
