package webui

// The console tree the contents rule admits (PLAN-WEB-001 W1d, D10 security
// condition a): the shell at the root and, under assets/, only files whose
// names carry a content-hash segment and one of the served extensions.
const (
	// indexFile is the shell: the SPA entry point every client route falls back to.
	indexFile = "index.html"
	// assetDir is the one directory the tree may hold, that of the hashed build assets.
	assetDir = "assets"
)

// The D10 security condition d) fixes the headers: nosniff on every answer,
// the self CSP and no-cache on the shell alone, a year of immutability on a
// content-hashed asset alone.
const (
	headerNosniff  = "X-Content-Type-Options"
	nosniffValue   = "nosniff"
	headerVary     = "Vary"
	varyEncoding   = "Accept-Encoding"
	headerEncoding = "Content-Encoding"
	headerAccept   = "Accept-Encoding"
	gzipCoding     = "gzip"
	anyCoding      = "*"
	headerPolicy   = "Content-Security-Policy"
	shellPolicy    = "default-src 'self'"
	headerCache    = "Cache-Control"
	shellCacheRule = "no-cache"
	assetCacheRule = "public, max-age=31536000, immutable"
)

// Each asset type is named, never sniffed, as nosniff promises the client.
const (
	htmlContentType    = "text/html; charset=utf-8"
	scriptContentType  = "text/javascript; charset=utf-8"
	styleContentType   = "text/css; charset=utf-8"
	jsonContentType    = "application/json"
	svgContentType     = "image/svg+xml"
	fontContentType    = "font/woff2"
	pngContentType     = "image/png"
	iconContentType    = "image/x-icon"
	octetStreamContent = "application/octet-stream"
)

// The console's two error answers share the API's {code,message} shape,
// which internal/server owns: webui imports the standard library only, so
// the bodies are written out here.
const (
	unknownAssetBody  = `{"code":"usage","message":"unknown asset"}`
	refusedMethodBody = `{"code":"usage","message":"method not allowed"}`
)

// minGzipSize is the smallest file compressed: below it the saving is
// not worth a second representation.
const minGzipSize = 1024

// console is a console tree validated and read whole: the shell and, by
// name, its content-hashed assets. gz holds an entry for every compressible
// file (a text type of at least minGzipSize bytes), keyed by tree name; the
// value is its gzip bytes, or nil when gzip was not smaller. newFromFS
// builds it once and nothing mutates it afterwards, so it is safe for
// concurrent requests.
type console struct {
	index []byte
	files map[string][]byte
	gz    map[string][]byte
}
