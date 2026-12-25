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
func flattenOverWhite(c color.Color) color.RGBA64 {
	r, g, b, a := c.RGBA()
	inv := 65535 - a
	return color.RGBA64{
		R: uint16(min(65535, r+inv)),
		G: uint16(min(65535, g+inv)),
		B: uint16(min(65535, b+inv)),
		A: 65535,
	}
}

func resampleBilinear(src image.Image, b image.Rectangle, tw, th int) *image.RGBA {
	out := image.NewRGBA(image.Rect(0, 0, tw, th))
	w, h := b.Dx(), b.Dy()
	if tw == w && th == h {
		for y := 0; y < th; y++ {
			for x := 0; x < tw; x++ {
				out.Set(x, y, flattenOverWhite(src.At(b.Min.X+x, b.Min.Y+y)))
			}
		}
		return out
	}
	scaleX := float64(w) / float64(tw)
	scaleY := float64(h) / float64(th)
	for y := 0; y < th; y++ {
		sy := (float64(y)+0.5)*scaleY - 0.5
		if sy < 0 {
			sy = 0
		}
		y0 := int(sy)
		y1 := y0 + 1
		if y1 >= h {
			y1 = h - 1
		}
		wy := sy - float64(y0)
		for x := 0; x < tw; x++ {
			sx := (float64(x)+0.5)*scaleX - 0.5
			if sx < 0 {
				sx = 0
			}
			x0 := int(sx)
			x1 := x0 + 1
			if x1 >= w {
				x1 = w - 1
			}
			wx := sx - float64(x0)

			c00 := flattenOverWhite(src.At(b.Min.X+x0, b.Min.Y+y0))
			c10 := flattenOverWhite(src.At(b.Min.X+x1, b.Min.Y+y0))
			c01 := flattenOverWhite(src.At(b.Min.X+x0, b.Min.Y+y1))
			c11 := flattenOverWhite(src.At(b.Min.X+x1, b.Min.Y+y1))

			w00 := (1 - wx) * (1 - wy)
			w10 := wx * (1 - wy)
			w01 := (1 - wx) * wy
			w11 := wx * wy

			out.SetRGBA64(x, y, color.RGBA64{
				R: uint16(w00*float64(c00.R) + w10*float64(c10.R) + w01*float64(c01.R) + w11*float64(c11.R)),
				G: uint16(w00*float64(c00.G) + w10*float64(c10.G) + w01*float64(c01.G) + w11*float64(c11.G)),
				B: uint16(w00*float64(c00.B) + w10*float64(c10.B) + w01*float64(c01.B) + w11*float64(c11.B)),
				A: 65535,
			})
		}
	}
	return out
}

func scaled(src image.Image, b image.Rectangle, maxSide int) image.Image {
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		out := image.NewRGBA(image.Rect(0, 0, 1, 1))
		draw.Draw(out, out.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
		return out
	}
	tw, th := w, h
	if w >= h && w > maxSide {
		tw = maxSide
		th = max(1, h*maxSide/w)
	} else if h > w && h > maxSide {
		th = maxSide
		tw = max(1, w*maxSide/h)
	}
	return resampleBilinear(src, b, tw, th)
}

func (s *Service) documentDimensions(ctx context.Context, documentID string) (int, int) {
	if s.db == nil || documentID == "" {
		return 0, 0
	}
	var doc struct {
		RubbingPath string
		Width       int
		Height      int
	}
	if err := s.db.WithContext(ctx).Table("oracle_documents").Select("rubbing_path, width, height").Where("document_id=?", documentID).Take(&doc).Error; err != nil {
		return 0, 0
	}
	if doc.Width > 0 && doc.Height > 0 {
		return doc.Width, doc.Height
	}
	if s.assets == nil || doc.RubbingPath == "" {
		return 0, 0
	}
	select {
	case s.assets.slots <- struct{}{}:
		defer func() { <-s.assets.slots }()
	case <-ctx.Done():
		return 0, 0
	}
	raw, err := s.assets.get("rubbing", doc.RubbingPath)
	if err != nil {
		return 0, 0
	}
	conf, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || conf.Width <= 0 || conf.Height <= 0 {
		return 0, 0
	}
	return conf.Width, conf.Height
}

func (s *Service) Image(ctx context.Context, id string, n int, kind, size string, whole bool) ([]byte, int, int, error) {
	payload, w, h, _, err := s.ImageDetailed(ctx, id, n, kind, size, whole)
	return payload, w, h, err
}

func (s *Service) ImageDetailed(ctx context.Context, id string, n int, kind, size string, whole bool) ([]byte, int, int, image.Rectangle, error) {
	sample, e := s.sample(ctx, id, n)
	if e != nil {
		return nil, 0, 0, image.Rectangle{}, e
	}
	archive, member := "hust", sample.Member
	if member == "" {
		archive = kind
		if archive == "preview" || archive == "" {
			archive = "rubbing"
		}
		if !allowed(archive, "rubbing", "facsimile") {
			return nil, 0, 0, image.Rectangle{}, invalid("图像类型无效")
		}
		var doc struct{ RubbingPath, FacsimilePath string }
		if e = s.db.WithContext(ctx).Table("oracle_documents").Where("document_id=?", sample.DocumentID).Take(&doc).Error; e != nil {
			return nil, 0, 0, image.Rectangle{}, e
		}
		member = doc.RubbingPath
		if archive == "facsimile" {
			member = doc.FacsimilePath
		}
	} else if whole {
		return nil, 0, 0, image.Rectangle{}, missing()
	}
	select {
	case s.assets.slots <- struct{}{}:
		defer func() { <-s.assets.slots }()
	case <-ctx.Done():
		return nil, 0, 0, image.Rectangle{}, ctx.Err()
	}
	raw, e := s.assets.get(archive, member)
	if e != nil {
		return nil, 0, 0, image.Rectangle{}, e
	}
	conf, _, e := image.DecodeConfig(bytes.NewReader(raw))
	if e != nil || conf.Width <= 0 || conf.Height <= 0 || int64(conf.Width)*int64(conf.Height) > 24_000_000 {
		return nil, 0, 0, image.Rectangle{}, missing()
	}
	im, _, e := image.Decode(bytes.NewReader(raw))
	if e != nil {
		return nil, 0, 0, image.Rectangle{}, e
	}
	b := im.Bounds()
	w, h := b.Dx(), b.Dy()
	var crop image.Rectangle
	if !whole && archive != "hust" {
		r, ok := bbox(sample.Bbox)
		if !ok {
			return nil, 0, 0, image.Rectangle{}, missing()
		}
		pad := max(8, min(r.Dx(), r.Dy())/5)
		b = r.Inset(-pad).Intersect(b)
		if b.Empty() {
			return nil, 0, 0, image.Rectangle{}, missing()
		}
		crop = b
	}
	maxSide := 184
	quality := 88
	switch size {
	case "", "thumb":
		if whole {
			maxSide = 420
			quality = 84
		}
	case "medium":
		maxSide = 620
		quality = 90
		if whole {
			maxSide = 720
			quality = 88
		}
	case "large":
		maxSide = 1200
		quality = 92
		if whole {
			maxSide = 1600
			quality = 92
		}
	case "full", "raw":
		maxSide = 2400
		quality = 94
	default:
		return nil, 0, 0, image.Rectangle{}, invalid("图像尺寸无效")
	}
	var out bytes.Buffer
	e = jpeg.Encode(&out, scaled(im, b, maxSide), &jpeg.Options{Quality: quality})
	return out.Bytes(), w, h, crop, e
}
