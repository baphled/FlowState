package webui

import (
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

func TestWebui(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Web UI Suite")
}

// shell is a console shell small enough to compare whole; it opens as the
// built one does, with the doctype schemas/http.json pins for web-console.
const shell = `<!doctype html><html lang="en"><head><title>FlowState</title></head><body><div id="app"></div></body></html>`

// The D10 security conditions as literals: the specs pin the contract, not
// the constants the handler names.
const (
	nosniff    = "nosniff"
	shellCSP   = "default-src 'self'"
	shellCache = "no-cache"
	assetCache = "public, max-age=31536000, immutable"
	htmlType   = "text/html; charset=utf-8"
	scriptType = "text/javascript; charset=utf-8"
	jsonType   = "application/json"

	// The console's two error answers share the API's {code,message} shape.
	notFoundBody         = `{"code":"usage","message":"unknown asset"}`
	methodNotAllowedBody = `{"code":"usage","message":"method not allowed"}`
)

// answer is one console answer compared whole.
type answer struct {
	status int
	header http.Header
	body   string
}

// serve answers one request made directly to h: the handler takes no
// token, config or environment input, so the headers are all a request carries.
func serve(h http.Handler, method, target string, headers map[string]string) answer {
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(method, target, nil)
	for name, value := range headers {
		req.Header.Set(name, value)
	}
	h.ServeHTTP(rec, req)
	return answer{rec.Code, rec.Header(), rec.Body.String()}
}

// answerOf builds the answer of body: the length is always declared, the
// policy and the cache rule only where the contract puts them.
func answerOf(status int, contentType, policy, cache, body string) answer {
	header := http.Header{
		"Content-Type":           {contentType},
		"X-Content-Type-Options": {nosniff},
		"Content-Length":         {strconv.Itoa(len(body))},
	}
	if policy != "" {
		header.Set("Content-Security-Policy", policy)
	}
	if cache != "" {
		header.Set("Cache-Control", cache)
	}
	return answer{status, header, body}
}

// builtTree is a conforming console tree: the shell, a hashed script and a
// hashed stylesheet.
func builtTree() fstest.MapFS {
	return fstest.MapFS{
		"index.html":                {Data: []byte(shell)},
		"assets/index-DGVVsbpI.js":  {Data: []byte("console.log('flowstate')")},
		"assets/index-C3d4e5f6.css": {Data: []byte("body{margin:0}")},
	}
}

var _ = Describe("The console handler over a built tree", func() {
	var h http.Handler

	BeforeEach(func() {
		var err error
		h, err = newFromFS(builtTree())
		Expect(err).NotTo(HaveOccurred())
	})

	It("answers the root with the whole shell and the shell headers", func() {
		Expect(serve(h, http.MethodGet, "/", nil)).
			To(Equal(answerOf(http.StatusOK, htmlType, shellCSP, shellCache, shell)))
	})

	DescribeTable("answers a client route with the shell (the history fallback)",
		func(target string) {
			Expect(serve(h, http.MethodGet, target, nil)).
				To(Equal(answerOf(http.StatusOK, htmlType, shellCSP, shellCache, shell)))
		},
		Entry("a session", "/sessions/01a1f000-0000-4000-8000-000000000001"),
		Entry("a nested route", "/sessions/01a1f000-0000-4000-8000-000000000001/events"),
		Entry("the API's own names", "/swarm/run"),
		Entry("a trailing slash", "/sessions/"),
		Entry("the shell by name", "/index.html"),
		Entry("a backslash, which is no separator", `/\..\index.html`),
	)

	It("serves a hashed asset immutably", func() {
		Expect(serve(h, http.MethodGet, "/assets/index-DGVVsbpI.js", nil)).
			To(Equal(answerOf(http.StatusOK, scriptType, "", assetCache, "console.log('flowstate')")))
	})

	DescribeTable("types each asset extension the contents rule admits",
		func(ext, typ string) {
			tree := builtTree()
			tree["assets/name-AbCd1234."+ext] = &fstest.MapFile{Data: []byte("x")}
			h, err := newFromFS(tree)
			Expect(err).NotTo(HaveOccurred())
			Expect(serve(h, http.MethodGet, "/assets/name-AbCd1234."+ext, nil)).
				To(Equal(answerOf(http.StatusOK, typ, "", assetCache, "x")))
		},
		Entry("js", "js", scriptType),
		Entry("css", "css", "text/css; charset=utf-8"),
		Entry("svg", "svg", "image/svg+xml"),
		Entry("woff2", "woff2", "font/woff2"),
		Entry("png", "png", "image/png"),
		Entry("ico", "ico", "image/x-icon"),
	)

	It("answers HEAD with the headers of GET and no body", func() {
		want := answerOf(http.StatusOK, scriptType, "", assetCache, "console.log('flowstate')")
		want.body = ""
		Expect(serve(h, http.MethodHead, "/assets/index-DGVVsbpI.js", nil)).To(Equal(want))
	})

	DescribeTable("answers a miss under assets with 404 usage, never the shell",
		func(target string) {
			Expect(serve(h, http.MethodGet, target, nil)).To(Equal(answerOf(http.StatusNotFound, jsonType, "", "", notFoundBody)))
		},
		Entry("a missing asset", "/assets/missing-abc12345.js"),
		Entry("the assets directory", "/assets/"),
		Entry("the assets directory without its slash", "/assets"),
		Entry("an asset under a directory name", "/assets/index-DGVVsbpI.js/"),
	)

	DescribeTable("refuses every method but GET and HEAD",
		func(method string) {
			Expect(serve(h, method, "/", nil)).
				To(Equal(answerOf(http.StatusMethodNotAllowed, jsonType, "", "", methodNotAllowedBody)))
		},
		Entry("POST", http.MethodPost),
		Entry("PUT", http.MethodPut),
		Entry("DELETE", http.MethodDelete),
		Entry("OPTIONS", http.MethodOptions),
	)

	DescribeTable("rejects a name that fails fs.ValidPath instead of cleaning it",
		func(target string) {
			Expect(serve(h, http.MethodGet, target, nil)).To(Equal(answerOf(http.StatusNotFound, jsonType, "", "", notFoundBody)))
		},
		Entry("encoded dot segments", "/%2e%2e/sessions"),
		Entry("an encoded slash in a dot segment", "/..%2fsessions"),
		Entry("encoded traversal under assets", "/assets/..%2f..%2fsessions"),
		Entry("dot segments under assets", "/assets/../index.html"),
		Entry("a dot segment", "/./index.html"),
		Entry("an empty segment", "//"),
	)

	It("serves the shell byte for byte whatever the request carries", func() {
		first := serve(h, http.MethodGet, "/sessions?token=abc", map[string]string{"Authorization": "Bearer tok-secret-1", "Cookie": "session=zzz"})
		second := serve(h, http.MethodGet, "/?token=zzz", map[string]string{"Authorization": "Bearer other", "Cookie": "session=abc"})
		Expect([]string{first.body, second.body}).To(ConsistOf(shell, shell))
	})

	It("accepts a shell with no assets at all", func() {
		h, err := newFromFS(fstest.MapFS{"index.html": {Data: []byte(shell)}})
		Expect(err).NotTo(HaveOccurred())
		Expect(serve(h, http.MethodGet, "/", nil)).To(Equal(answerOf(http.StatusOK, htmlType, shellCSP, shellCache, shell)))
	})
})

// grown is the built tree holding one more entry at extra.
func grown(extra string) fstest.MapFS {
	tree := builtTree()
	tree[extra] = &fstest.MapFile{Data: []byte("x")}
	return tree
}

var _ = DescribeTable("The contents rule rejects a tree that is not a built console",
	func(tree fstest.MapFS, want string) {
		_, err := newFromFS(tree)
		Expect(err).To(MatchError(ContainSubstring(want)))
	},
	Entry("a source map", grown("assets/index-DGVVsbpI.js.map"), "assets/index-DGVVsbpI.js.map"),
	Entry("a dot-file beside the shell", grown(".keep"), ".keep"),
	Entry("a dot-file under assets", grown("assets/.DS_Store"), "assets/.DS_Store"),
	Entry("an unhashed asset", grown("assets/app.js"), "assets/app.js"),
	Entry("a hash too short to be one", grown("assets/app-1234567.js"), "assets/app-1234567.js"),
	Entry("a hash too long to be one, so a name that only looks hashed", grown("assets/my-long-name.js"), "assets/my-long-name.js"),
	Entry("an extension the console does not serve", grown("assets/data-AbCd1234.json"), "assets/data-AbCd1234.json"),
	Entry("the shell under assets", grown("assets/index-AbCd1234.html"), "assets/index-AbCd1234.html"),
	Entry("a nested directory", grown("assets/nested/index-AbCd12345.js"), "assets/nested"),
	Entry("a directory named index.html, so no shell", fstest.MapFS{"index.html/x.js": {Data: []byte("x")}}, "index.html"),
	Entry("an extra file at the root", grown("favicon.ico"), "favicon.ico"),
	Entry("an extra directory at the root", grown("static/app.js"), "static"),
)

var _ = Describe("The contents rule without a shell", func() {
	It("rejects the committed placeholder alone, naming the absent shell", func() {
		_, err := newFromFS(fstest.MapFS{".keep": {Data: []byte("placeholder")}})
		Expect(err).To(MatchError(ContainSubstring("index.html is absent")))
	})

	It("returns no handler with the error", func() {
		h, _ := newFromFS(grown("assets/index-DGVVsbpI.js.map"))
		Expect(h).To(BeNil())
	})
})

// The specs below run against the tree the test binary really embeds: the
// placeholder alone (make test), or the built console once make web-embed
// has copied web/dist over it (make web-embed-check). Each holds in both
// states and fails when a shell is embedded beside a file the rule rejects.
var _ = Describe("The embedded tree", Label("embedded"), func() {
	It("is a built console, or is rejected while the shell is not embedded", func() {
		want := "accepted"
		if !shellEmbedded() {
			want = "index.html is absent"
		}
		Expect(consoleVerdict()).To(ContainSubstring(want))
	})

	It("serves every embedded file byte for byte, the shell at the root", func() {
		want := []string{}
		if shellEmbedded() {
			want = append(want, "/ 200 as embedded: true")
			for _, name := range embeddedNames() {
				if name != indexFile {
					want = append(want, "/"+name+" 200 as embedded: true")
				}
			}
		}
		Expect(embeddedAnswers()).To(Equal(want))
	})
})

// shellEmbedded reports whether the test binary embeds the shell.
func shellEmbedded() bool {
	_, err := fs.ReadFile(assets, assetDir+"/"+indexFile)
	return err == nil
}

// consoleVerdict is what New() makes of the embedded tree: "accepted", or
// the reason it is rejected.
func consoleVerdict() string {
	_, err := New()
	if err != nil {
		return err.Error()
	}
	return "accepted"
}

// embeddedNames lists, in walk order, every file the binary embeds under
// the console root.
func embeddedNames() []string {
	names := []string{}
	err := fs.WalkDir(assets, assetDir, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			names = append(names, strings.TrimPrefix(name, assetDir+"/"))
		}
		return nil
	})
	must(err)
	return names
}

// embeddedAnswers requests, from the console New() makes of the embedded
// tree, the root and every embedded file besides the shell, and reports each
// as its target, status and whether the body is the embedded bytes. Nothing
// is served while no shell is embedded (the spec above holds the rejection),
// and a tree New() refuses is reported as rejected with the reason.
func embeddedAnswers() []string {
	if !shellEmbedded() {
		return []string{}
	}
	names := embeddedNames()
	h, err := New()
	if err != nil {
		return []string{"rejected: " + err.Error()}
	}
	out := []string{embeddedAnswer(h, "", indexFile)}
	for _, name := range names {
		if name != indexFile {
			out = append(out, embeddedAnswer(h, name, name))
		}
	}
	return out
}

// embeddedAnswer reports the answer of /target against the embedded name.
func embeddedAnswer(h http.Handler, target, name string) string {
	want, err := fs.ReadFile(assets, assetDir+"/"+name)
	must(err)
	got := serve(h, http.MethodGet, "/"+target, nil)
	return fmt.Sprintf("/%s %d as embedded: %t", target, got.status, got.body == string(want))
}

func must(err error) {
	if err != nil {
		panic(err)
	}
}
