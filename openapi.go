package vulcain

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/legacy"
	"go.uber.org/zap"
)

// openAPI is used to find the URL of a relation using an OpenAPI description
type openAPI struct {
	swagger *openapi3.T
	servers openapi3.Servers
	router  routers.Router
	logger  *zap.Logger
}

// newOpenAPI creates a ne openAPI instance
func newOpenAPI(file string, logger *zap.Logger) *openAPI {
	swagger, err := openapi3.NewLoader().LoadFromFile(file)
	if err != nil {
		panic(err)
	}

	router, err := legacy.NewRouter(swagger)
	if err != nil {
		panic(err)
	}

	// The servers are matched by getRoute, the router only has to know the paths
	servers := basePaths(swagger.Servers)
	swagger.Servers = nil

	return &openAPI{
		swagger,
		servers,
		router,
		logger,
	}
}

// originRe matches the scheme and the host of a server URL
var originRe = regexp.MustCompile(`^(?:[^/]*:)?//[^/]*`)

// basePaths returns the servers without their scheme and their host.
// The URL of an incoming request has neither of them, and a gateway can be reached through another host than the documented one.
// A variable matches a single path segment, so servers having variables are also added with the default values, which can be longer.
func basePaths(servers openapi3.Servers) openapi3.Servers {
	if len(servers) == 0 {
		return openapi3.Servers{{}}
	}

	paths := make(openapi3.Servers, 0, len(servers))
	for _, s := range servers {
		paths = append(paths, &openapi3.Server{URL: originRe.ReplaceAllString(s.URL, "")})

		if len(s.Variables) == 0 {
			continue
		}

		u := s.URL
		for name, variable := range s.Variables {
			if variable != nil {
				u = strings.ReplaceAll(u, "{"+name+"}", variable.Default)
			}
		}

		paths = append(paths, &openapi3.Server{URL: originRe.ReplaceAllString(u, "")})
	}

	return paths
}

// getRoute gets the routers.Route instance related to the given URL
// The URL of its server is the base path used by the given URL
func (o *openAPI) getRoute(u *url.URL) *routers.Route {
	route, err := o.findRoute(u.EscapedPath())
	if err != nil {
		o.logger.Debug("route not found in the OpenAPI specification", zap.Stringer("url", u), zap.Error(err))
	}

	return route
}

func (o *openAPI) findRoute(path string) (*routers.Route, error) {
	// The base path is added to the relations: starting with "//", it would be the host of another server
	if strings.HasPrefix(path, "//") {
		return nil, routers.ErrPathNotFound
	}

	err := routers.ErrPathNotFound
	for _, server := range o.servers {
		_, remaining, ok := server.MatchRawURL(path)
		if !ok {
			continue
		}

		var unescaped string
		if unescaped, err = url.PathUnescape(remaining); err != nil {
			continue
		}

		var route *routers.Route
		if route, _, err = o.router.FindRoute(&http.Request{Method: "GET", URL: &url.URL{Path: unescaped}}); err != nil {
			continue
		}

		// The router shares its routes between the requests
		r := *route
		r.Server = &openapi3.Server{URL: strings.TrimSuffix(path, remaining)}

		return &r, nil
	}

	return nil, err
}

// getRelation generated the link for the given parameters
// TODO: support operationRef in addition to operationId
func (o *openAPI) getRelation(r *routers.Route, selector, value string) string {
	rel := o.generateLinkForOperation(r.Operation, selector, value)
	if rel == "" {
		o.logger.Error("openAPI Link not found (using operationRef isn't supported yet)")

		return ""
	}

	return r.Server.URL + rel
}

// generateLinkForOperation uses the first response having a link for the selector to generate a URL
func (o *openAPI) generateLinkForOperation(operation *openapi3.Operation, selector, value string) string {
	for code, responseRef := range operation.Responses.Map() {
		if (!strings.HasPrefix(code, "2")) || responseRef.Value == nil {
			continue
		}

		if rel := o.generateLinkForResponse(responseRef.Value, selector, value); rel != "" {
			return rel
		}
	}

	// Fallback on the default response
	if d := operation.Responses.Default(); d != nil && d.Value != nil {
		if rel := o.generateLinkForResponse(d.Value, selector, value); rel != "" {
			return rel
		}
	}

	return ""
}

// generateLinkForResponse uses the openapi3.Response extracted from the OpenAPI description to generate a URL
func (o *openAPI) generateLinkForResponse(response *openapi3.Response, selector, value string) string {
	for _, linkRef := range response.Links {
		if linkRef == nil || linkRef.Value == nil {
			continue
		}

		var parameter string
		for p, s := range linkRef.Value.Parameters {
			if s == "$response.body#"+selector {
				parameter = p
				break
			}
		}

		if parameter != "" && linkRef.Value.OperationID != "" {
			return o.generateLink(linkRef.Value.OperationID, parameter, value)
		}
	}

	return ""
}

// generateLink uses the template IRI extracted from the OpenAPI description to generate a URL
func (o *openAPI) generateLink(operationID, parameter, value string) string {
	for path, i := range o.swagger.Paths.Map() {
		if op := i.GetOperation("GET"); op != nil && op.OperationID == operationID {
			return strings.ReplaceAll(path, "{"+parameter+"}", url.PathEscape(value))
		}
	}

	o.logger.Debug("operation not found in the OpenAPI specification", zap.String("operationID", operationID))

	return ""
}
