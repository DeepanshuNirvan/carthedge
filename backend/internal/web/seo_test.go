package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The marketing home reaches crawlers that run no JavaScript: the page's gist
// sits in a <noscript> before the React root, and the head says it may be
// indexed with large previews and carries the schema.org graph.
func TestHomeIsReadableWithoutJavaScript(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"),
		[]byte(`<!doctype html><html><head><title>x</title></head><body><div id="root"></div></body></html>`), 0o600); err != nil {
		t.Fatal(err)
	}
	h, err := New(nil, dir, "https://carthedge.in", nil)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	h.Mount(mux)

	get := func(path string) string {
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, httptest.NewRequest(http.MethodGet, path, nil))
		return res.Body.String()
	}
	home := get("/")
	for _, want := range []string{
		`<noscript><main><h1>`, `</noscript><div id="root">`,
		`content="index,follow,max-image-preview:large`, `"@graph"`, `"SoftwareApplication"`, `"featureList"`,
		// not only the AI: the store, the orders and the records are there to read too
		"Your own online store", "Order management on one board", "GST invoices", "Sales analytics and reports",
	} {
		if !strings.Contains(home, want) {
			t.Errorf("home missing %q", want)
		}
	}
	if app := get("/app/orders"); strings.Contains(app, "<noscript>") || strings.Contains(app, "index,follow") {
		t.Error("the seller app must stay noindex and carry no marketing fallback")
	}
}

// The head the server sends and the one React sets are written twice; a visitor
// must never see the title change after the page loads.
func TestHomeHeadMatchesTheFrontend(t *testing.T) {
	src, err := os.ReadFile("../../../frontend/src/marketing/pages/HomePage.tsx")
	if err != nil {
		t.Skip("frontend sources are not here")
	}
	for _, want := range []string{defaultTitle, defaultDesc} {
		if !strings.Contains(string(src), `"`+want+`"`) {
			t.Errorf("HomePage.tsx does not carry %q", want)
		}
	}
}

// A search-phrase page takes its words from the solutions.json the build puts
// next to index.html: its own title, the FAQ schema and a readable fallback,
// with a 200. A near-miss slug is still a hard 404.
func TestSolutionPagesComeFromSolutionsJSON(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("index.html", `<!doctype html><html><head><title>x</title></head><body><div id="root"></div></body></html>`)
	write("solutions.json", `{"pages":[{"slug":"instagram-dm-automation","label":"DM automation",
		"seo":{"title":"Instagram DM Automation | CartHedge","description":"d"},
		"hero":{"title":"Instagram DM automation","titleAccent":"that <closes>","sub":"s"},
		"sections":[{"title":"What it does","items":[{"title":"Price","copy":"from your catalog"}]}],
		"faqs":[{"q":"Allowed?","a":"Yes"}]}]}`)
	h, err := New(nil, dir, "https://carthedge.in", nil)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	h.Mount(mux)
	get := func(path string) *httptest.ResponseRecorder {
		res := httptest.NewRecorder()
		mux.ServeHTTP(res, httptest.NewRequest(http.MethodGet, path, nil))
		return res
	}
	res := get("/instagram-dm-automation")
	body := res.Body.String()
	if res.Code != http.StatusOK {
		t.Fatalf("status %d", res.Code)
	}
	for _, want := range []string{
		"<title>Instagram DM Automation | CartHedge</title>", `content="index,follow`, `"FAQPage"`,
		"<noscript><main><h1>Instagram DM automation that &lt;closes&gt;</h1>", "<strong>Price</strong>: from your catalog",
		`<link rel="canonical" href="https://carthedge.in/instagram-dm-automation"/>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("solution page missing %q", want)
		}
	}
	if got := get("/instagram-dm-automationx").Code; got != http.StatusNotFound {
		t.Errorf("unknown slug: status %d, want 404", got)
	}
}
