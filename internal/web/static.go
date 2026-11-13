package web

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/http"
	"path"
	"strings"
)

//go:embed static
var staticFS embed.FS

// Типы задаются явно: mime.TypeByExtension на Windows читает реестр, и .js там бывает text/plain.
var contentTypes = map[string]string{
	".css": "text/css; charset=utf-8",
	".js":  "text/javascript; charset=utf-8",
	".svg": "image/svg+xml",
}

// asset — встроенный файл, подготовленный к раздаче: хэш для адреса и сжатая копия.
type asset struct {
	body, gz    []byte
	contentType string
	hash        string // первые 12 символов sha256 содержимого
}

// assets раздаёт встроенную статику по адресу /static/{имя}?v={хэш}. Хэш в адресе меняется
// вместе с файлом, поэтому браузер может кэшировать файл бессрочно.
type assets map[string]asset

func loadAssets() (assets, error) {
	out := assets{}
	err := fs.WalkDir(staticFS, "static", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		body, err := staticFS.ReadFile(p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(body)
		var gz bytes.Buffer
		w, _ := gzip.NewWriterLevel(&gz, gzip.BestCompression)
		if _, err := w.Write(body); err != nil {
			return err
		}
		if err := w.Close(); err != nil {
			return err
		}
		name := strings.TrimPrefix(p, "static/")
		if contentTypes[path.Ext(p)] == "" {
			return fmt.Errorf("static %s: unknown content type", name)
		}
		out[name] = asset{
			body: body, gz: gz.Bytes(), hash: hex.EncodeToString(sum[:])[:12],
			contentType: contentTypes[path.Ext(p)],
		}
		return nil
	})
	return out, err
}

// URL — адрес файла с хэшем содержимого. Неизвестное имя — ошибка программиста, паника при рендере.
func (a assets) URL(name string) string {
	f, ok := a[name]
	if !ok {
		panic(fmt.Sprintf("web: unknown asset %q", name))
	}
	return "/static/" + name + "?v=" + f.hash
}

func (a assets) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f, ok := a[r.PathValue("name")]
	if !ok {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Content-Type", f.contentType)
	h.Set("Vary", "Accept-Encoding")
	if r.URL.Query().Get("v") == f.hash {
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		h.Set("Cache-Control", "no-cache")
	}
	body := f.body
	if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		h.Set("Content-Encoding", "gzip")
		body = f.gz
	}
	_, _ = w.Write(body)
}
