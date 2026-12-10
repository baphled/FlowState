// Package webui serves the embedded web console (PLAN-WEB-001 W1d): a
// built SPA's shell and its content-hashed assets, read-only. It is a
// standard-library-only transport adapter (ADR-007, D5): internal/server
// mounts it under /ui/ and it imports nothing else in the module.
package webui

import (
	"bytes"
	"compress/gzip"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

// assets is the embedded console tree: the shell, its hashed assets under
// assets/ and, in a fresh checkout, the committed .keep placeholder alone.
// The all: prefix is what lets a tree holding only that dot-file compile.
//
//go:embed all:assets
var assets embed.FS

// hashedAssetName matches the name of a content-hashed build asset,
// <name>-<hash>.<ext>: a hash of exactly eight base64url characters, the
// length Vite emits, and an extension the console serves. A build whose hash
// format changes fails closed, and web-embed-check names the file.
var hashedAssetName = regexp.MustCompile(`^[A-Za-z0-9_-]+-[A-Za-z0-9_-]{8}\.(js|css|svg|woff2|png|ico)$`)

// New returns the console handler over the embedded assets/ tree. The tree
// must hold index.html and nothing but content-hashed build assets under
// assets/ (readTree); any other file makes New return an error, so a binary
// built without the console, or with a tree that would serve more than the
// console, is never served. The handler takes no token, configuration or
// environment input.
func New() (http.Handler, error) {
	tree, err := fs.Sub(assets, assetDir)
	if err != nil {
		return nil, err
	}
	return newFromFS(tree)
}

// newFromFS builds the console handler over fsys, the root of a console
// tree, once readTree has validated it.
func newFromFS(fsys fs.FS) (http.Handler, error) {
	index, files, err := readTree(fsys)
	if err != nil {
		return nil, err
	}
	c := &console{index: index, files: files, gz: map[string][]byte{}}
	c.compress(indexFile, index, htmlContentType)
	for name, body := range files {
		c.compress(name, body, contentType(name))
	}
	return c, nil
}

// compressible reports whether a content type is text that gzip shrinks:
// HTML, JavaScript, CSS, JSON or SVG.
func compressible(ctype string) bool {
	switch ctype {
	case htmlContentType, scriptContentType, styleContentType, jsonContentType, svgContentType:
		return true
	}
	return false
}

// compress records the gzip form of a compressible file of at least
// minGzipSize bytes, once, at construction. It keeps the gzip bytes only
// when smaller than the original; a nil entry still marks the file as one
// whose answers vary on Accept-Encoding.
func (c *console) compress(name string, body []byte, ctype string) {
	if !compressible(ctype) || len(body) < minGzipSize {
		return
	}
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err == nil {
		_, err = zw.Write(body)
	}
	if err == nil {
		err = zw.Close()
	}
	if err != nil || buf.Len() >= len(body) {
		c.gz[name] = nil
		return
	}
	c.gz[name] = buf.Bytes()
}

// writeFile answers body, or its gzip form when the file has one and the
// request accepts gzip. Every answer for a compressible file varies on
// Accept-Encoding.
func (c *console) writeFile(w http.ResponseWriter, r *http.Request, name string, body []byte) {
	zipped, compressibleFile := c.gz[name]
	if compressibleFile {
		w.Header().Set(headerVary, varyEncoding)
		if zipped != nil && acceptsGzip(r.Header.Values(headerAccept)) {
			w.Header().Set(headerEncoding, gzipCoding)
			body = zipped
		}
	}
	writeBody(w, r, http.StatusOK, body)
}

// acceptsGzip reports whether Accept-Encoding values name gzip, or * when
// gzip is not named, with a q-value above 0. An unknown coding is ignored
// and a malformed q-value counts as no gzip for that coding.
func acceptsGzip(values []string) bool {
	gzipQ, starQ := -1.0, -1.0
	for _, value := range values {
		for _, item := range strings.Split(value, ",") {
			coding, q := parseCoding(item)
			switch coding {
			case gzipCoding:
				gzipQ = q
			case anyCoding:
				starQ = q
			}
		}
	}
	if gzipQ >= 0 {
		return gzipQ > 0
	}
	return starQ > 0
}

// parseCoding splits one Accept-Encoding item into its lower-cased coding
// and q-value: 1 when absent, 0 when malformed.
func parseCoding(item string) (coding string, q float64) {
	parts := strings.Split(item, ";")
	coding = strings.ToLower(strings.TrimSpace(parts[0]))
	q = 1
	for _, param := range parts[1:] {
		key, val, found := strings.Cut(strings.TrimSpace(param), "=")
		if !found || !strings.EqualFold(strings.TrimSpace(key), "q") {
			continue
		}
		q = parseQ(strings.TrimSpace(val))
	}
	return coding, q
}

// parseQ reads an RFC 9110 qvalue (0 to 1, at most three decimals); any
// other text is 0.
func parseQ(val string) float64 {
	whole, frac, _ := strings.Cut(val, ".")
	if (whole != "0" && whole != "1") || len(frac) > 3 || strings.Trim(frac, "0123456789") != "" {
		return 0
	}
	q, err := strconv.ParseFloat(val, 64)
	if err != nil || q > 1 {
		return 0
	}
	return q
}

// readTree validates fsys against the contents rule and reads it whole:
// index.html at the root and, under assets/, only content-hashed build
// assets. A source map, a dot-file, an unhashed asset, a nested or extra
// directory and any other file are errors, so nothing but a built console
// is ever served.
func readTree(fsys fs.FS) (index []byte, files map[string][]byte, err error) {
	index, err = fs.ReadFile(fsys, indexFile)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil, fmt.Errorf("web console tree: %s is absent: %w", indexFile, err)
	case err != nil:
		return nil, nil, fmt.Errorf("web console tree: %w", err)
	}
	files = map[string][]byte{}
	err = fs.WalkDir(fsys, ".", func(name string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		return readEntry(fsys, name, d, files)
	})
	if err != nil {
		return nil, nil, err
	}
	return index, files, nil
}

// readEntry reads one walked entry into files when the contents rule admits
// it, and names it otherwise.
func readEntry(fsys fs.FS, name string, d fs.DirEntry, files map[string][]byte) error {
	asset, underAssets := strings.CutPrefix(name, assetDir+"/")
	switch {
	case name == "." || name == indexFile:
		return nil
	case name == assetDir && d.IsDir():
		return nil
	case !underAssets || d.IsDir() || !hashedAssetName.MatchString(asset):
		return fmt.Errorf("web console tree: %s is not part of a built console", name)
	}
	body, err := fs.ReadFile(fsys, name)
	if err != nil {
		return fmt.Errorf("web console tree: %w", err)
	}
	files[name] = body
	return nil
}

// ServeHTTP answers the shell at the root and on every client route (the
// SPA history fallback), a hashed asset by name, and 404 usage for a miss
// under assets/, a directory or a name that is not a valid fs path. Only
// GET and HEAD are served; every answer carries nosniff.
func (c *console) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeUsage(w, r, http.StatusMethodNotAllowed, refusedMethodBody)
		return
	}
	name, directory, ok := requestName(r.URL.Path)
	_, underAssets := strings.CutPrefix(name, assetDir+"/")
	switch {
	case !ok || directory && (name == assetDir || underAssets):
		writeUsage(w, r, http.StatusNotFound, unknownAssetBody)
	case name == assetDir || underAssets:
		c.writeAsset(w, r, name)
	default:
		c.writeShell(w, r)
	}
}

// requestName is the console-tree name of the request path, whether it
// names a directory (a trailing slash after a name) and whether it is a
// name at all: the root is empty, a client route may keep its trailing
// slash, and an encoded dot segment or an empty segment is refused. Nothing
// is cleaned: fs.ValidPath alone decides.
func requestName(urlPath string) (name string, directory, ok bool) {
	p := strings.TrimPrefix(urlPath, "/")
	name = strings.TrimSuffix(p, "/")
	directory = p != name && name != ""
	return name, directory, p == "" || fs.ValidPath(name)
}

// writeShell answers the shell byte for byte as embedded, with the self
// CSP and no-cache: it is not immutable, and nothing is substituted in it.
func (c *console) writeShell(w http.ResponseWriter, r *http.Request) {
	w.Header().Set(headerNosniff, nosniffValue)
	w.Header().Set("Content-Type", htmlContentType)
	w.Header().Set(headerPolicy, shellPolicy)
	w.Header().Set(headerCache, shellCacheRule)
	c.writeFile(w, r, indexFile, c.index)
}

// writeAsset answers a hashed asset with a year of immutability, or 404
// usage when no such asset is embedded.
func (c *console) writeAsset(w http.ResponseWriter, r *http.Request, name string) {
	body, found := c.files[name]
	if !found {
		writeUsage(w, r, http.StatusNotFound, unknownAssetBody)
		return
	}
	w.Header().Set(headerNosniff, nosniffValue)
	w.Header().Set("Content-Type", contentType(name))
	w.Header().Set(headerCache, assetCacheRule)
	c.writeFile(w, r, name, body)
}

// writeUsage answers an api-error body with nosniff.
func writeUsage(w http.ResponseWriter, r *http.Request, status int, body string) {
	w.Header().Set(headerNosniff, nosniffValue)
	w.Header().Set("Content-Type", jsonContentType)
	writeBody(w, r, status, []byte(body))
}

// writeBody declares the whole body's length, then writes its bytes for GET
// only: a HEAD writes no body, and no byte goes out before all are known.
func writeBody(w http.ResponseWriter, r *http.Request, status int, body []byte) {
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(status)
	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

// contentType is the type of an asset's extension.
func contentType(name string) string {
	switch name[strings.LastIndexByte(name, '.')+1:] {
	case "js":
		return scriptContentType
	case "css":
		return styleContentType
	case "svg":
		return svgContentType
	case "woff2":
		return fontContentType
	case "png":
		return pngContentType
	case "ico":
		return iconContentType
	}
	return octetStreamContent
}
