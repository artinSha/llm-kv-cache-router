package api

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/artinSha/llm-kv-cache-router/internal/openai"
)

// errTruncated means the backend's response ended early, after the
// gateway had already sent the status line, so it can no longer answer
// with an error status.
var errTruncated = errors.New("backend response truncated")

func isEventStream(h http.Header) bool {
	return strings.HasPrefix(h.Get("Content-Type"), "text/event-stream")
}

// relaySSE forwards a Server-Sent Events stream one complete event at a
// time, flushing after each.
//
// Forwarding whole events, rather than raw bytes as they arrive, is what
// makes failures clean. If the backend dies mid-stream, the client has
// only ever seen complete events, so the gateway can drop the partial one
// and append a well-formed error event. With byte-level copying the error
// could land in the middle of a JSON chunk and corrupt it.
//
// A stream counts as complete only if the backend closes it at an event
// boundary. A crashed backend shows up as io.ErrUnexpectedEOF (Go's HTTP
// client reports a chunked body that ends without its final chunk that
// way), or as a stream ending mid-event.
func relaySSE(w http.ResponseWriter, body io.Reader) error {
	flusher, _ := w.(http.Flusher)
	flush := func() {
		if flusher != nil {
			flusher.Flush()
		}
	}

	br := bufio.NewReaderSize(body, 32<<10)
	var event bytes.Buffer
	for {
		line, err := br.ReadBytes('\n')
		event.Write(line)

		if err == nil {
			if !isBlankLine(line) {
				continue // more lines in this event
			}
			if _, werr := w.Write(event.Bytes()); werr != nil {
				return werr // client is gone; nobody to tell
			}
			flush()
			event.Reset()
			continue
		}

		if err == io.EOF && event.Len() == 0 {
			return nil // clean end at an event boundary
		}
		if err == io.EOF {
			err = io.ErrUnexpectedEOF // ended mid-event
		}
		// Drop the partial event and end with an error event instead.
		writeSSEError(w, "upstream stream ended unexpectedly: "+err.Error())
		flush()
		return errors.Join(errTruncated, err)
	}
}

// isBlankLine reports whether line is an SSE event terminator: an empty
// line, with "\n" or "\r\n" ending.
func isBlankLine(line []byte) bool {
	return len(line) == 1 || (len(line) == 2 && line[0] == '\r')
}

// writeSSEError writes an error as an SSE event. The shape matches the
// OpenAI error body, which the official client libraries recognise in a
// stream and raise as an API error.
func writeSSEError(w io.Writer, msg string) {
	b, _ := json.Marshal(openai.ErrorResponse{Error: openai.ErrorDetail{Message: msg, Type: "upstream_error"}})
	w.Write([]byte("data: "))
	w.Write(b)
	w.Write([]byte("\n\n"))
}

// relayBody copies a non-streaming response body, flushing after every
// read. A non-streaming body is a single JSON document, so there's no way
// to append an error to it. If the copy fails, relayBody returns
// errTruncated and the caller aborts the connection, so the client sees a
// failed request instead of a cut-off body that looks complete.
func relayBody(w http.ResponseWriter, body io.Reader) error {
	flusher, _ := w.(http.Flusher)
	buf := make([]byte, 32<<10)
	for {
		n, err := body.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return werr
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return errors.Join(errTruncated, err)
		}
	}
}
