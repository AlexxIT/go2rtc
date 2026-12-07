package xnet

import (
	"io"
	"net/http"
)

// RequestBody combines an incoming HTTP request body with a response
// controller to expose read deadlines without bypassing HTTP body framing.
// It must only be used during the lifetime of the handler.
type RequestBody struct {
	io.ReadCloser
	*http.ResponseController
}

// NewRequestBody wraps the body of r with deadline support from w.
func NewRequestBody(w http.ResponseWriter, r *http.Request) *RequestBody {
	return &RequestBody{
		ReadCloser:         r.Body,
		ResponseController: http.NewResponseController(w),
	}
}
