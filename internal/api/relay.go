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

// errTruncated means the backend's reply stopped partway, after the client
// had already been told the request succeeded (status 200).
var errTruncated = errors.New("backend response truncated")

func isEventStream(h http.Header) bool {
	return strings.HasPrefix(h.Get("Content-Type"), "text/event-stream")
}

// relaySSE passes a streamed reply (SSE, see docs/GLOSSARY.md) to the
// client one whole event at a time, sending each as soon as it's complete.
//
// Passing whole events is what lets failures end cleanly: if the backend
// dies mid-stream, the half-received event is dropped and a proper error
// event is sent instead. Copying raw bytes could cut an event in half.
//
// A backend that crashes shows up as io.ErrUnexpectedEOF, or as a stream
// that ends in the middle of an event.
//
// onEvent, if not nil, is called with each event after it's sent (for
// metrics).
func relaySSE(w http.ResponseWriter, body io.Reader, onEvent func(event []byte)) error {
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
			if onEvent != nil {
				onEvent(event.Bytes())
			}
			event.Reset()
			continue
		}

		if err == io.EOF && event.Len() == 0 {
			return nil // clean end at an event boundary
		}
		if err == io.EOF {
			err = io.ErrUnexpectedEOF // ended mid-event
		}
		// Drop the half-received event and end with an error event.
		writeSSEError(w, "upstream stream ended unexpectedly: "+err.Error())
		flush()
		return errors.Join(errTruncated, err)
	}
}

// isBlankLine reports whether line is empty ("\n" or "\r\n"), which marks
// the end of an event.
func isBlankLine(line []byte) bool {
	return len(line) == 1 || (len(line) == 2 && line[0] == '\r')
}

// writeSSEError writes an error as a stream event, in the OpenAI error
// format that client libraries recognise.
func writeSSEError(w io.Writer, msg string) {
	b, _ := json.Marshal(openai.ErrorResponse{Error: openai.ErrorDetail{Message: msg, Type: "upstream_error"}})
	w.Write([]byte("data: "))
	w.Write(b)
	w.Write([]byte("\n\n"))
}

// relayBody copies a non-streamed reply to the client. Such a reply is a
// single JSON document, so an error can't be added to its end. If copying
// fails it returns errTruncated, and the caller drops the connection.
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
