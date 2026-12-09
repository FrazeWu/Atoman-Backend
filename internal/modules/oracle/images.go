package oracle

import (
	"archive/zip"
	"bytes"
	"context"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/encoding/simplifiedchinese"
)

type archive struct {
	reader *zip.ReadCloser
	files  map[string]*zip.File
}
type archiveStore struct {
	root     string
	mu       sync.Mutex
	archives map[string]*archive
	slots    chan struct{}
}

func newArchiveStore(root string) *archiveStore {
	return &archiveStore{root: root, archives: map[string]*archive{}, slots: make(chan struct{}, 2)}
}
func (a *archiveStore) archive(kind string) (*archive, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if z := a.archives[kind]; z != nil {
		return z, nil
	}
	var rel string
	switch kind {
	case "hust":
		rel = "HUST-OBC/HUST-OBC.zip"
	case "rubbing", "facsimile":
		rel = "OBIMD/" + kind + ".zip"
	default:
		return nil, missing()
	}
	r, err := zip.OpenReader(filepath.Join(a.root, rel))
	if err != nil {
		return nil, err
	}
	z := &archive{reader: r, files: make(map[string]*zip.File, len(r.File))}
	for _, f := range r.File {
		if f.FileInfo().IsDir() {
			continue
		}
		z.files[f.Name] = f
		if f.NonUTF8 || !utf8.ValidString(f.Name) {
			if name, e := charmap.CodePage437.NewDecoder().String(f.Name); e == nil {
				z.files[name] = f
			}
			if name, e := simplifiedchinese.GB18030.NewDecoder().String(f.Name); e == nil {
				z.files[name] = f
			}
		}
	}
	a.archives[kind] = z
	return z, nil
}
func (a *archiveStore) get(kind, member string) ([]byte, error) {
	if member == "" || strings.HasPrefix(member, "/") || strings.Contains(member, "../") {
		return nil, missing()
	}
	z, err := a.archive(kind)
	if err != nil {
		return nil, err
	}
	f := z.files[member]
	if f == nil {
		if raw, e := charmap.CodePage437.NewEncoder().String(member); e == nil {
			f = z.files[raw]
			if f == nil {
				if decoded, e := simplifiedchinese.GB18030.NewDecoder().String(raw); e == nil {
					f = z.files[decoded]
				}
			}
		}
	}
	if f == nil || f.UncompressedSize64 > 26_000_000 {
		return nil, missing()
	}
	r, e := f.Open()
	if e != nil {
		return nil, e
	}
	defer r.Close()
	return io.ReadAll(io.LimitReader(r, 26_000_001))
}
func bbox(s string) (image.Rectangle, bool) {
	p := strings.Split(s, ",")
	if len(p) != 4 {
		return image.Rectangle{}, false
	}
	n := [4]int{}
	for i, v := range p {
		x, e := strconv.Atoi(strings.TrimSpace(v))
		if e != nil || x < 0 || x > 100000 {
			return image.Rectangle{}, false
		}
		n[i] = x
	}
	if n[2] == 0 || n[3] == 0 {
		return image.Rectangle{}, false
	}
	return image.Rect(n[0], n[1], n[0]+n[2], n[1]+n[3]), true
}
func scaled(src image.Image, b image.Rectangle, maxSide int, square bool) image.Image {
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return image.NewRGBA(image.Rect(0, 0, 1, 1))
	}
	tw, th := w, h
	if square {
		maxSide -= 20
	}
	if w >= h && w > maxSide {
		tw = maxSide
		th = max(1, h*maxSide/w)
	} else if h > w && h > maxSide {
		th = maxSide
		tw = max(1, w*maxSide/h)
	}
	cw, ch := tw, th
	if square {
		cw = maxSide + 20
		ch = cw
	}
	out := image.NewRGBA(image.Rect(0, 0, cw, ch))
	draw.Draw(out, out.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	ox, oy := (cw-tw)/2, (ch-th)/2
	for y := 0; y < th; y++ {
		for x := 0; x < tw; x++ {
			out.Set(ox+x, oy+y, src.At(b.Min.X+x*w/tw, b.Min.Y+y*h/th))
		}
	}
	return out
}
func (s *Service) Image(ctx context.Context, id string, n int, kind, size string, whole bool) ([]byte, int, int, error) {
	sample, e := s.sample(ctx, id, n)
	if e != nil {
		return nil, 0, 0, e
	}
	archive, member := "hust", sample.Member
	if member == "" {
		archive = kind
		if archive == "preview" || archive == "" {
			archive = "rubbing"
		}
		if !allowed(archive, "rubbing", "facsimile") {
			return nil, 0, 0, invalid("图像类型无效")
		}
		var doc struct{ RubbingPath, FacsimilePath string }
		if e = s.db.WithContext(ctx).Table("oracle_documents").Where("document_id=?", sample.DocumentID).Take(&doc).Error; e != nil {
			return nil, 0, 0, e
		}
		member = doc.RubbingPath
		if archive == "facsimile" {
			member = doc.FacsimilePath
		}
	} else if whole {
		return nil, 0, 0, missing()
	}
	select {
	case s.assets.slots <- struct{}{}:
		defer func() { <-s.assets.slots }()
	case <-ctx.Done():
		return nil, 0, 0, ctx.Err()
	}
	raw, e := s.assets.get(archive, member)
	if e != nil {
		return nil, 0, 0, e
	}
	conf, _, e := image.DecodeConfig(bytes.NewReader(raw))
	if e != nil || conf.Width <= 0 || conf.Height <= 0 || int64(conf.Width)*int64(conf.Height) > 24_000_000 {
		return nil, 0, 0, missing()
	}
	im, _, e := image.Decode(bytes.NewReader(raw))
	if e != nil {
		return nil, 0, 0, e
	}
	b := im.Bounds()
	w, h := b.Dx(), b.Dy()
	if !whole && archive != "hust" {
		r, ok := bbox(sample.Bbox)
		if !ok {
			return nil, 0, 0, missing()
		}
		pad := max(4, min(r.Dx(), r.Dy())/8)
		b = r.Inset(-pad).Intersect(b)
		if b.Empty() {
			return nil, 0, 0, missing()
		}
	}
	maxSide := 184
	switch size {
	case "", "thumb":
	case "medium":
		maxSide = 620
	case "large":
		maxSide = 1000
	default:
		return nil, 0, 0, invalid("图像尺寸无效")
	}
	if whole {
		maxSide = 1600
	}
	var out bytes.Buffer
	e = jpeg.Encode(&out, scaled(im, b, maxSide, !whole), &jpeg.Options{Quality: 83})
	return out.Bytes(), w, h, e
}
