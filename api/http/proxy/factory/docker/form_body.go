package docker

import (
	"io"
	"mime"
	"net/http"
)

// rejectFormBody stops the daemon from reading parameters that Portainer never
// checked. Docker merges a form body into the query parameters and lets the body
// win, while authorization and registry selection here read the query only.
// An empty body is let through: some clients label one as a form. The returned
// response is nil when the request may go on.
func rejectFormBody(r *http.Request, unversionedPath string) (*http.Response, error) {
	if !carriesForm(r.Header, unversionedPath) || r.Body == nil || r.Body == http.NoBody {
		return nil, nil
	}

	if n, err := io.ReadFull(r.Body, make([]byte, 1)); n == 0 && err == io.EOF {
		r.Body, r.ContentLength = http.NoBody, 0

		return nil, nil
	}

	return textError(http.StatusBadRequest, "Form encoded bodies are not supported. Send Docker parameters in the query string.")
}

func carriesForm(header http.Header, unversionedPath string) bool {
	for _, value := range header.Values("Content-Type") {
		// Parsed as net/http does in the daemon: a bad parameter does not stop
		// it from reading the body.
		switch mediaType, _, _ := mime.ParseMediaType(value); mediaType {
		case "application/x-www-form-urlencoded":
			return true
		case "multipart/form-data":
			// The uploads Portainer supports. A build is rewritten into a tar
			// archive here, and an upload is read by the agent.
			switch unversionedPath {
			case "/build", "/browse/put", "/v2/browse/put":
			default:
				return true
			}
		}
	}

	return false
}
