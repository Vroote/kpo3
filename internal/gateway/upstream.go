package gateway

import (
	"log"
	"net/http"
	"os"

	"vyshbuild/internal/api"
)

type upstreamError struct {
	status  int
	code    string
	message string
}

func (failure upstreamError) write(writer http.ResponseWriter, artifactID string) {
	api.WriteError(writer, failure.status, failure.code, failure.message, artifactID)
}

func (failure upstreamError) unavailable() bool {
	return failure.status == http.StatusServiceUnavailable || failure.status == http.StatusGatewayTimeout
}

func (service handler) call(request *http.Request, name, label string) (*http.Response, *upstreamError) {
	response, err := service.client.Do(request)
	if err != nil {
		log.Printf("%s request: %v", label, err)
		if os.IsTimeout(err) {
			return nil, statusError(http.StatusGatewayTimeout, name, label)
		}
		return nil, statusError(http.StatusServiceUnavailable, name, label)
	}
	return response, nil
}

func statusError(status int, name, label string) *upstreamError {
	switch status {
	case http.StatusServiceUnavailable:
		return &upstreamError{status: status, code: name + "_unavailable", message: label + " is unavailable."}
	case http.StatusGatewayTimeout:
		return &upstreamError{status: status, code: name + "_timeout", message: label + " did not respond in time."}
	default:
		return badResponse(name, label)
	}
}

func readError(err error, name, label string) *upstreamError {
	log.Printf("decode %s response: %v", label, err)
	if os.IsTimeout(err) {
		return statusError(http.StatusGatewayTimeout, name, label)
	}
	return badResponse(name, label)
}

func badResponse(name, label string) *upstreamError {
	return &upstreamError{
		status:  http.StatusBadGateway,
		code:    name + "_bad_response",
		message: label + " returned an unexpected response.",
	}
}
