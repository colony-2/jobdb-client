package remote

import (
	"bytes"
	"io"
	"net/http"
	"net/url"
	"strings"
)

func setWirePath(r *http.Request, path string) error {
	decoded, e := url.PathUnescape(path)
	if e != nil {
		return e
	}
	r.URL.Path = decoded
	r.URL.RawPath = path
	return nil
}

func replaceWireBody(r *http.Request, raw []byte) {
	r.Body = io.NopCloser(bytes.NewReader(raw))
	r.ContentLength = int64(len(raw))
	r.GetBody = func() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(raw)), nil }
}

func readWireBody(r *http.Request) ([]byte, error) {
	if r.Body == nil {
		return nil, nil
	}
	defer r.Body.Close()
	return io.ReadAll(r.Body)
}

func projectPathScopedQuery(path string) bool {
	return strings.HasSuffix(path, "/goals/query") || strings.HasSuffix(path, "/dependency-waits/query")
}
