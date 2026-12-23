package vulcain

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

const openapiFixture = "./fixtures/openapi.yaml"

func TestNewOpenAPI(t *testing.T) {
	assert.NotNil(t, newOpenAPI(openapiFixture, zap.NewNop()))
	assert.Panics(t, func() {
		newOpenAPI("notexists", zap.NewNop())
	})
}

func TestGetRoute(t *testing.T) {
	oa := newOpenAPI(openapiFixture, zap.NewNop())

	u, _ := url.Parse("/oa/books/123")
	assert.NotNil(t, oa.getRoute(u))

	u, _ = url.Parse("/notexists")
	assert.Nil(t, oa.getRoute(u))
}

func TestGetRelation(t *testing.T) {
	oa := newOpenAPI(openapiFixture, zap.NewNop())

	u, _ := url.Parse("/oa/books/123")
	r := oa.getRelation(oa.getRoute(u), "/author", "456")
	assert.Equal(t, "/oa/authors/456", r)

	u, _ = url.Parse("/oa/books.json")
	r = oa.getRelation(oa.getRoute(u), "/member/*", "1936")
	assert.Equal(t, "/oa/books/1936", r)

	u, _ = url.Parse("/oa/books.json")
	r = oa.getRelation(oa.getRoute(u), "/notexists", "1891")
	assert.Equal(t, "", r)
}

func TestGenerateLink(t *testing.T) {
	oa := newOpenAPI(openapiFixture, zap.NewNop())
	l := oa.generateLink("notexists", "nestor", "makhno")
	assert.Equal(t, "", l)
}

// newOpenAPIWithServers creates a copy of the fixture having the given servers
func newOpenAPIWithServers(t *testing.T, servers string) string {
	t.Helper()

	fixture, err := os.ReadFile(openapiFixture)
	require.NoError(t, err)

	file := filepath.Join(t.TempDir(), "openapi.yaml")
	require.NoError(t, os.WriteFile(file, append([]byte("servers: "+servers+"\n"), fixture...), 0o600))

	return file
}

func TestGetRelationServers(t *testing.T) {
	version := "variables: {version: {default: v1}}"
	base := "variables: {base: {default: %s}}"

	for _, tc := range []struct {
		name, servers, url, expected string
	}{
		{"base path", "[{url: /api}]", "/api/oa/books/1", "/api/oa/authors/456"},
		{"base path with a trailing slash", "[{url: /api/}]", "/api/oa/books/1", "/api/oa/authors/456"},
		{"root", "[{url: /}]", "/oa/books/1", "/oa/authors/456"},
		{"full URL", "[{url: 'https://example.com'}]", "/oa/books/1", "/oa/authors/456"},
		{"full URL with a base path", "[{url: 'https://example.com/api'}]", "/api/oa/books/1", "/api/oa/authors/456"},
		{"absolute request URL", "[{url: 'https://example.com/api'}]", "http://localhost/api/oa/books/1", "/api/oa/authors/456"},
		{"variable", "[{url: '/{version}', " + version + "}]", "/v2/oa/books/1", "/v2/oa/authors/456"},
		{"variable in a full URL", "[{url: 'https://example.com/{version}/api', " + version + "}]", "/v2/api/oa/books/1", "/v2/api/oa/authors/456"},
		{"escaped base path", "[{url: '/{version}', " + version + "}]", "/a%20b/oa/books/1", "/a%20b/oa/authors/456"},
		{"variable with several segments", "[{url: 'https://example.com/{base}', " + fmt.Sprintf(base, "api/v1") + "}]", "/api/v1/oa/books/1", "/api/v1/oa/authors/456"},
		{"variable with the slash", "[{url: 'https://example.com{base}', " + fmt.Sprintf(base, "/api") + "}]", "/api/oa/books/1", "/api/oa/authors/456"},
		{"variable with the full URL", "[{url: '{base}', " + fmt.Sprintf(base, "'https://example.com/api'") + "}]", "/api/oa/books/1", "/api/oa/authors/456"},
		{"variable before a text", "[{url: '/{base}-api', " + fmt.Sprintf(base, "us-east") + "}]", "/us-east-api/oa/books/1", "/us-east-api/oa/authors/456"},
		{"no scheme", "[{url: //example.com/api}]", "/api/oa/books/1", "/api/oa/authors/456"},
		{"default response", "[{url: /api}]", "/api/oa/books.json", "/api/oa/books/456"},
		{"second server", "[{url: 'https://example.com'}, {url: 'https://staging.example.com/api'}]", "/api/oa/books/1", "/api/oa/authors/456"},
		{"outside of the base path", "[{url: /api}]", "/oa/books/1", ""},
		{"longer segment than the base path", "[{url: /api}]", "/apis/oa/books/1", ""},
		{"empty variable", "[{url: '/{version}', " + version + "}]", "//oa/books/1", ""},
		{"host as a variable", "[{url: '/{base}/{version}', variables: {base: {default: api}, version: {default: v1}}}]", "//evil.example/oa/books/1", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			oa := newOpenAPI(newOpenAPIWithServers(t, tc.servers), zap.NewNop())

			// Like net/http does, a leading "//" is a part of the path
			u, err := url.ParseRequestURI(tc.url)
			require.NoError(t, err)

			route := oa.getRoute(u)
			if tc.expected == "" {
				assert.Nil(t, route)

				return
			}

			require.NotNil(t, route)

			selector := "/author"
			if strings.HasSuffix(tc.url, "/books.json") {
				selector = "/member/*"
			}
			assert.Equal(t, tc.expected, oa.getRelation(route, selector, "456"))
		})
	}
}

// The router returns the same route to all the requests, the base path of a request must not leak in the others
func TestGetRouteKeepsBasePaths(t *testing.T) {
	oa := newOpenAPI(newOpenAPIWithServers(t, "[{url: '/{version}', variables: {version: {default: v1}}}]"), zap.NewNop())

	first := oa.getRoute(&url.URL{Path: "/v1/oa/books/1"})
	second := oa.getRoute(&url.URL{Path: "/v2/oa/books/1"})

	assert.Equal(t, "/v1/oa/authors/456", oa.getRelation(first, "/author", "456"))
	assert.Equal(t, "/v2/oa/authors/456", oa.getRelation(second, "/author", "456"))
}

func TestGetRouteEscapedPath(t *testing.T) {
	file := newOpenAPIWithServers(t, "[{url: /api}]")
	content, err := os.ReadFile(file)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(file, bytes.Replace(content, []byte("/oa/books/{id}"), []byte("/oa/my books/{id}"), 1), 0o600))

	oa := newOpenAPI(file, zap.NewNop())
	u, err := url.Parse("/api/oa/my%20books/1")
	require.NoError(t, err)

	assert.NotNil(t, oa.getRoute(u))
}

func TestGenerateLinkEscapesValue(t *testing.T) {
	oa := newOpenAPI(openapiFixture, zap.NewNop())

	assert.Equal(t, "/oa/authors/AC%2FDC%3F%20100%25", oa.generateLink("getAuthor", "id", "AC/DC? 100%"))
}

func TestApplyOpenAPIServers(t *testing.T) {
	v := New(WithOpenAPIFile(newOpenAPIWithServers(t, "[{url: 'https://example.com/api'}]")))

	req := httptest.NewRequest(http.MethodGet, "/api/oa/books/1", nil)
	req.Header.Set("Preload", `"/author"`)
	rw := struct{ http.ResponseWriter }{httptest.NewRecorder()}
	req = req.WithContext(v.CreateRequestContext(rw, req))
	defer v.Finish(req, false)

	header := http.Header{"Content-Type": []string{"application/json"}}
	body, err := v.Apply(req, rw, strings.NewReader(`{"author": "AC/DC"}`), header)

	require.NoError(t, err)
	assert.Equal(t, `{"author": "AC/DC"}`, string(body))
	assert.Equal(t, []string{"</api/oa/authors/AC%2FDC>; rel=preload; as=fetch"}, header["Link"])
}
