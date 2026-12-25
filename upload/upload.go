// Package upload stores uploaded files safely.
//
//   - the content type is sniffed from the bytes (not trusted from the client)
//
//   - the stored name is a random UUID and the extension comes from the MIME type
//
//   - HTML, SVG, JS and other executable types are rejected by default
//
//   - writes go through os.Root, so path traversal is impossible
//
//   - files are served with nosniff and a sandbox CSP
//
//     file, err := c.Upload("avatar", upload.Options{Folder: "avatars", MaxSize: 2 << 20, Types: upload.Images})
//     // file.URL = "/uploads/avatars/6f1c…e2.webp"
package upload

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/seip25/bluebird-go/config"
)

// Common type sets.
var (
	Images    = []string{"image/png", "image/jpeg", "image/webp", "image/gif", "image/avif"}
	Documents = []string{"application/pdf", "text/plain", "text/csv",
		"application/vnd.openxmlformats-officedocument.wordprocessingml.document",
		"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", "application/msword", "application/vnd.ms-excel"}
	Media = []string{"audio/mpeg", "audio/wav", "audio/ogg", "video/mp4", "video/webm"}
	XML   = []string{"text/xml", "application/xml"}
)

var extensions = map[string]string{
	"image/png": ".png", "image/jpeg": ".jpg", "image/webp": ".webp", "image/gif": ".gif", "image/avif": ".avif",
	"image/bmp": ".bmp", "image/x-icon": ".ico", "application/pdf": ".pdf", "text/plain": ".txt", "text/csv": ".csv",
	"application/zip": ".zip", "application/json": ".json", "text/xml": ".xml", "application/xml": ".xml",
	"audio/mpeg": ".mp3", "audio/wav": ".wav", "audio/wave": ".wav",
	"audio/ogg": ".ogg", "video/mp4": ".mp4", "video/webm": ".webm", "application/msword": ".doc", "application/vnd.ms-excel": ".xls",
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document":   ".docx",
	"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":         ".xlsx",
	"application/vnd.openxmlformats-officedocument.presentationml.presentation": ".pptx",
	"image/svg+xml": ".svg", "text/html": ".html",
}

var dangerous = map[string]bool{
	"text/html": true, "image/svg+xml": true, "application/javascript": true, "text/javascript": true,
	"application/xhtml+xml": true, "application/x-httpd-php": true, "application/x-sh": true,
	"application/x-msdownload": true,
}

var xmlTypes = map[string]bool{
	"text/xml":        true,
	"application/xml": true,
}

// generic sniff results that may be refined with the declared type.
var generic = map[string]bool{"application/octet-stream": true, "application/zip": true, "text/plain": true, "application/x-ole-storage": true}

var folderRe = regexp.MustCompile(`^[a-z0-9_-]+(/[a-z0-9_-]+)*$`)

// Options for Save.
type Options struct {
	Folder           string   // subfolder inside the upload root ([a-z0-9_-], "/" allowed)
	MaxSize          int64    // bytes (default UPLOAD_MAX_SIZE or 10 MB)
	Types            []string // allowed MIME types (default Images + Documents, plus XML if AllowXML is true)
	AllowDangerous   bool     // allow HTML/SVG/JS (served as attachments)
	AllowXML         bool     // allow XML data files without enabling HTML/SVG/JS (served as attachments)
	KeepOriginalName bool     // use a slug of the original name + random suffix
}

// File is a stored file.
type File struct {
	Name     string `json:"name"`     // stored name
	Original string `json:"original"` // client file name
	Path     string `json:"path"`     // relative to the upload root
	URL      string `json:"url"`
	Size     int64  `json:"size"`
	MIME     string `json:"mime"`
}

// Errors.
var (
	ErrTooLarge = errors.New("upload: file too large")
	ErrType     = errors.New("upload: file type not allowed")
	ErrFolder   = errors.New("upload: invalid folder")
	ErrEmpty    = errors.New("upload: empty file")
)

// Root returns the upload directory (UPLOAD_DIR, default storage/uploads).
func Root() string { return config.Path(config.Get("UPLOAD_DIR", "storage/uploads")) }

// URLPrefix returns the public URL prefix (UPLOAD_URL, default /uploads).
func URLPrefix() string { return "/" + strings.Trim(config.Get("UPLOAD_URL", "/uploads"), "/") }

// Save validates and stores a multipart file.
func Save(fh *multipart.FileHeader, o Options) (*File, error) {
	if fh == nil {
		return nil, ErrEmpty
	}
	max := o.MaxSize
	if max <= 0 {
		max = config.Int64("UPLOAD_MAX_SIZE", 10<<20)
	}
	if fh.Size > max {
		return nil, fmt.Errorf("%w (max %d MB)", ErrTooLarge, max>>20)
	}
	src, err := fh.Open()
	if err != nil {
		return nil, err
	}
	defer src.Close()
	return SaveReader(src, fh.Filename, fh.Header.Get("Content-Type"), o)
}

// SaveReader stores data from r (declared may be "").
func SaveReader(r io.Reader, original, declared string, o Options) (*File, error) {
	max := o.MaxSize
	if max <= 0 {
		max = config.Int64("UPLOAD_MAX_SIZE", 10<<20)
	}
	folder := strings.Trim(o.Folder, "/")
	if folder != "" && (!folderRe.MatchString(folder) || strings.Contains(folder, "..")) {
		return nil, ErrFolder
	}
	head := make([]byte, 512)
	n, err := io.ReadFull(r, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return nil, err
	}
	head = head[:n]
	if n == 0 {
		return nil, ErrEmpty
	}
	sniffed, _, _ := strings.Cut(http.DetectContentType(head), ";")
	if sniffed == "text/plain" || sniffed == "application/octet-stream" {
		if trimmed := bytes.TrimPrefix(head, []byte("\xEF\xBB\xBF")); len(trimmed) < len(head) {
			if s2, _, _ := strings.Cut(http.DetectContentType(trimmed), ";"); xmlTypes[s2] {
				sniffed = s2
			}
		}
	}
	mt := sniffed
	declared, _, _ = mime.ParseMediaType(declared)
	if dangerous[declared] && !o.AllowDangerous {
		return nil, ErrType
	}
	if xmlTypes[declared] && !looksLikeXMLContent(head) && !o.AllowDangerous {
		return nil, ErrType
	}
	if generic[sniffed] && declared != "" && !dangerous[declared] {
		mt = declared
	}
	if looksLikeDangerousMarkup(head) && !o.AllowDangerous {
		return nil, ErrType
	}
	if looksLikeXMLDecl(head) && !o.AllowXML && !o.AllowDangerous {
		return nil, ErrType
	}
	types := o.Types
	if len(types) == 0 {
		types = append(append([]string{}, Images...), Documents...)
		if o.AllowXML {
			types = append(types, XML...)
		}
	}
	if dangerous[mt] && !o.AllowDangerous {
		return nil, ErrType
	}
	if xmlTypes[mt] && !o.AllowXML && !o.AllowDangerous {
		return nil, ErrType
	}
	if !allowed(types, mt) {
		return nil, fmt.Errorf("%w (%s)", ErrType, mt)
	}
	ext := extensions[mt]
	if ext == "" {
		exts, _ := mime.ExtensionsByType(mt)
		if len(exts) > 0 {
			ext = exts[0]
		}
	}
	name := randomName() + ext
	if o.KeepOriginalName {
		base := slug(strings.TrimSuffix(filepath.Base(original), filepath.Ext(original)))
		if base != "" {
			name = base + "-" + randomName()[:8] + ext
		}
	}

	rootDir := Root()
	if err := os.MkdirAll(rootDir, 0o755); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if folder != "" {
		if err := root.MkdirAll(folder, 0o755); err != nil {
			return nil, err
		}
	}
	rel := path.Join(folder, name)
	dst, err := root.OpenFile(rel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, err
	}
	written, err := io.Copy(dst, io.LimitReader(io.MultiReader(bytes.NewReader(head), r), max+1))
	closeErr := dst.Close()
	if err == nil {
		err = closeErr
	}
	if err == nil && written > max {
		err = ErrTooLarge
	}
	if err != nil {
		_ = root.Remove(rel)
		return nil, err
	}
	return &File{Name: name, Original: filepath.Base(original), Path: rel, URL: URLPrefix() + "/" + rel, Size: written, MIME: mt}, nil
}

// SaveAll stores every file of a multipart field (stops at the first error
// and removes the files stored so far).
func SaveAll(files []*multipart.FileHeader, o Options) ([]*File, error) {
	var out []*File
	for _, fh := range files {
		f, err := Save(fh, o)
		if err != nil {
			for _, s := range out {
				_ = Delete(s.Path)
			}
			return nil, fmt.Errorf("%s: %w", fh.Filename, err)
		}
		out = append(out, f)
	}
	return out, nil
}

// Delete removes a stored file (path relative to the upload root).
func Delete(rel string) error {
	root, err := os.OpenRoot(Root())
	if err != nil {
		return err
	}
	defer root.Close()
	return root.Remove(strings.TrimPrefix(rel, "/"))
}

// Handler serves the upload root safely (mounted by the App at UPLOAD_URL).
func Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/") || strings.Contains(r.URL.Path, "..") {
			http.NotFound(w, r)
			return
		}
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Security-Policy", "default-src 'none'; img-src 'self'; media-src 'self'; style-src 'unsafe-inline'; sandbox")
		h.Set("Cache-Control", "public, max-age=86400")
		ext := strings.ToLower(path.Ext(r.URL.Path))
		switch ext {
		case ".png", ".jpg", ".jpeg", ".webp", ".gif", ".avif", ".mp4", ".webm", ".mp3", ".wav", ".ogg", ".pdf", ".ico", ".bmp":
		default:
			h.Set("Content-Disposition", "attachment")
		}
		// Resolved per request (desktop data dir). os.Root does not follow links
		// that leave the directory.
		root, err := os.OpenRoot(Root())
		if err != nil {
			h.Del("Cache-Control")
			http.NotFound(w, r)
			return
		}
		defer root.Close()
		http.FileServerFS(root.FS()).ServeHTTP(w, r)
	})
}

func allowed(types []string, mt string) bool {
	for _, t := range types {
		if t == mt || t == "*" || (strings.HasSuffix(t, "/*") && strings.HasPrefix(mt, strings.TrimSuffix(t, "*"))) {
			return true
		}
	}
	return false
}

func looksLikeDangerousMarkup(head []byte) bool {
	s := strings.ToLower(string(bytes.TrimSpace(bytes.TrimPrefix(head, []byte("\xEF\xBB\xBF")))))
	for _, p := range []string{"<!doctype html", "<html", "<script", "<svg", "<?php", "<iframe"} {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}

func looksLikeXMLDecl(head []byte) bool {
	s := strings.ToLower(string(bytes.TrimSpace(bytes.TrimPrefix(head, []byte("\xEF\xBB\xBF")))))
	return strings.Contains(s, "<?xml")
}

func looksLikeXMLContent(head []byte) bool {
	s := bytes.TrimSpace(bytes.TrimPrefix(head, []byte("\xEF\xBB\xBF")))
	return bytes.HasPrefix(s, []byte("<"))
}

func randomName() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

func slug(s string) string {
	s = strings.Trim(slugRe.ReplaceAllString(strings.ToLower(s), "-"), "-")
	if len(s) > 60 {
		s = s[:60]
	}
	return s
}
