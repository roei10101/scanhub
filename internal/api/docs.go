package api

import (
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"fmt"
	"net/http"
	"regexp"
)

// docsPage renders the OpenAPI document with Scalar. The script is
// pinned to one version with a subresource integrity hash, so a change on
// the CDN cannot run in this origin.
//
//go:embed docs/index.html
var docsPage []byte

// docsCSP allows the pinned CDN script and only the inline script that
// is in docsPage, by hash. It is computed once so editing the page never
// leaves a stale hash behind.
var docsCSP = func() string {
	m := regexp.MustCompile(`(?s)<script>(.*?)</script>`).FindSubmatch(docsPage)
	if m == nil {
		panic("docs page has no inline script")
	}
	sum := sha256.Sum256(m[1])
	return fmt.Sprintf("default-src 'none'; "+
		"script-src https://cdn.jsdelivr.net 'sha256-%s'; "+
		"style-src 'unsafe-inline'; img-src 'self' data:; font-src 'self' data:; "+
		"connect-src 'self'; worker-src blob:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'",
		base64.StdEncoding.EncodeToString(sum[:]))
}()

func docs(w http.ResponseWriter, _ *http.Request) {
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", docsCSP)
	// The page is static; let browsers keep it for a while.
	h.Set("Cache-Control", "public, max-age=300")
	_, _ = w.Write(docsPage)
}

// root sends visitors who open the bare host to the reference.
func root(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/docs", http.StatusFound)
}
