package trace

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestWriteReadRoundTrip(t *testing.T) {
	in := []Record{
		{Index: 0, Kind: KindAgent, Session: "s1", AgentType: 2, Turn: 1,
			Path: "/v1/chat/completions", Body: json.RawMessage(`{"messages":[]}`)},
		{Index: 1, Kind: KindOneShot, Path: "/v1/chat/completions", Body: json.RawMessage(`{"x":1}`)},
	}
	var buf bytes.Buffer
	if err := Write(&buf, in); err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(buf.String(), "\n"); n != 2 {
		t.Fatalf("got %d lines, want 2", n)
	}
	out, err := Read(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(in, out) {
		t.Fatalf("round trip mismatch:\n%+v\n%+v", in, out)
	}
}

func TestReadRejectsIncompleteRecords(t *testing.T) {
	if _, err := Read(strings.NewReader(`{"i":0,"kind":"agent"}` + "\n")); err == nil {
		t.Fatal("record without path/body accepted")
	}
	if _, err := Read(strings.NewReader(`{"i":0,`)); err == nil {
		t.Fatal("truncated JSON accepted")
	}
}
