package remote

import (
	"net/http"
)

type infrastructureTransport func(*http.Request) (*http.Response, error)

func (f infrastructureTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
