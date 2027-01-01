package remote

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/colony-2/jobdb-client/pkg/jobdb/internal/projectwire"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

type projectWireRoute struct {
	method, path, request string
	responses             map[int]string
}

func projectWireJSON(raw []byte, name string, toProject bool) ([]byte, error) {
	return projectwire.JSON(raw, name, toProject)
}

func matchProjectWire(method, path string) (projectWireRoute, bool) {
	for _, r := range projectWireRoutes {
		if r.method != method {
			continue
		}
		a, b := strings.Split(r.path, "/"), strings.Split(path, "/")
		if len(a) != len(b) {
			continue
		}
		match := true
		for i := range a {
			if strings.HasPrefix(a[i], "{") && strings.HasSuffix(a[i], "}") {
				if b[i] == "" {
					match = false
				}
				continue
			}
			if a[i] != b[i] {
				match = false
				break
			}
		}
		if match {
			return r, true
		}
	}
	// Existing protected extensions carry no scope-bearing response envelopes.
	if isProvenancePath(path) && method == http.MethodGet {
		return projectWireRoute{}, true
	}
	return projectWireRoute{}, false
}

func projectLocation(location string, toProject bool) string {
	from, to := "/v1/tenants/", "/v1/projects/"
	if !toProject {
		from, to = to, from
	}
	if strings.HasPrefix(location, from) {
		return to + strings.TrimPrefix(location, from)
	}
	return location
}

// projectTransport is selected only by NewProjectRuntime. It sends one request
// on the project contract and returns its result without legacy fallback.
type projectTransport struct{ next http.RoundTripper }

func (t projectTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	path := r.URL.EscapedPath()
	i := strings.Index(path, "/v1/tenants/")
	poll := strings.HasSuffix(path, "/v1/jobs/poll")
	if i < 0 && !poll {
		return t.next.RoundTrip(r)
	}
	routePath := path
	if i >= 0 {
		routePath = path[i:]
	}
	if poll {
		routePath = "/v1/jobs/poll"
	}
	route, ok := matchProjectWire(r.Method, routePath)
	if !ok {
		return nil, fmt.Errorf("unsupported project operation")
	}
	q := r.Clone(r.Context())
	var raw []byte
	var e error
	if r.Body != nil {
		raw, e = readWireBody(r)
		if e != nil {
			return nil, e
		}
	}
	if poll {
		var body map[string]json.RawMessage
		if e = json.Unmarshal(raw, &body); e != nil {
			return nil, e
		}
		var id string
		if e = json.Unmarshal(body["tenantId"], &id); e != nil || id == "" {
			return nil, fmt.Errorf("project ID is required")
		}
		delete(body, "tenantId")
		raw, e = json.Marshal(body)
		path = strings.TrimSuffix(path, "/v1/jobs/poll") + "/v1/projects/" + url.PathEscape(id) + "/jobs/poll"
	} else {
		path = path[:i] + strings.Replace(path[i:], "/v1/tenants/", "/v1/projects/", 1)
		if projectPathScopedQuery(routePath) {
			var body map[string]json.RawMessage
			e = json.Unmarshal(raw, &body)
			if e == nil {
				delete(body, "tenantId")
				raw, e = json.Marshal(body)
			}
		} else {
			raw, e = projectWireJSON(raw, route.request, true)
		}
	}
	if e != nil {
		return nil, e
	}
	if e = setWirePath(q, path); e != nil {
		return nil, e
	}
	if r.Body != nil {
		replaceWireBody(q, raw)
	}
	res, e := t.next.RoundTrip(q)
	if e != nil {
		return res, e
	}
	if l := res.Header.Get("Location"); l != "" {
		res.Header.Set("Location", projectLocation(l, false))
	}
	if res.StatusCode >= 300 || route.responses[res.StatusCode] == "" {
		return res, nil
	}
	defer res.Body.Close()
	raw, e = io.ReadAll(res.Body)
	if e != nil {
		return nil, e
	}
	raw, e = projectWireJSON(raw, route.responses[res.StatusCode], false)
	if e != nil {
		return nil, e
	}
	res.Body = io.NopCloser(bytes.NewReader(raw))
	res.ContentLength = int64(len(raw))
	res.Header.Set("Content-Length", strconv.Itoa(len(raw)))
	return res, nil
}

// NewProjectRuntime explicitly selects project resource DTOs and routes. New
// remains the retained tenant client, including for mutations and error retries.
func NewProjectRuntime(baseURL string, client *http.Client, options ...Option) (*Runtime, error) {
	if client == nil {
		client = http.DefaultClient
	}
	copy := *client
	next := copy.Transport
	if next == nil {
		next = http.DefaultTransport
	}
	copy.Transport = projectTransport{next: next}
	runtime, err := New(baseURL, &copy, options...)
	if err != nil {
		return nil, err
	}
	runtime.projectScoped = true
	return runtime, nil
}
