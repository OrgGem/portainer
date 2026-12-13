package logexport

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/segmentio/encoding/json"
	"github.com/stretchr/testify/require"
)

func sampleDefinition() Definition {
	return Definition{Parser: "json", Stream: "both", Format: Format{Codec: "CSV", Separator: ",", Fields: []Field{
		{"app.status", "code", "integer", "503", true},
		{"app.done", "success", "boolean", "", true},
		{"message", "msg", "string", "", true},
		{"app.password", "secret", "string", "", true},
		{"app.missing", "fallback", "integer", "1", true},
		{"app.other", "ignored", "number", "", false},
	}}}
}
func TestEncode(t *testing.T) {
	d := sampleDefinition()
	e := Event{Message: `{"status":0,"done":false,"message":"Hà Nội, \"đã xong\"\nline","password":"do-not-export","other":8}`}
	result, err := d.Encode(e)
	require.NoError(t, err)
	require.Equal(t, "0,false,\"Hà Nội, \"\"đã xong\"\"\nline\",[REDACTED],1\n", string(result))
	d.Format.Codec = "JSONL"
	result, err = d.Encode(e)
	require.NoError(t, err)
	require.JSONEq(t, `{"code":0,"success":false,"msg":"Hà Nội, \"đã xong\"\nline","secret":"[REDACTED]","fallback":1}`, string(result))
	require.Equal(t, 1, bytes.Count(result, []byte("\n")))
	_, err = d.Encode(Event{Message: "bad json"})
	require.ErrorIs(t, err, ErrMalformed)
	d.Format.Codec = "TSV"
	result, err = d.Encode(Event{Message: `{"message":"=SUM(123)"}`})
	require.NoError(t, err)
	require.Equal(t, "503\t\t'=SUM(123)\t[REDACTED]\t1\n", string(result))
	d.Parser = "text"
	result, err = d.Encode(Event{Message: "password=TOPSECRET"})
	require.NoError(t, err)
	require.NotContains(t, string(result), "TOPSECRET")
}

func TestDockerFrames(t *testing.T) {
	ts := "2026-12-13T15:04:28.193Z "
	var buf bytes.Buffer
	frame := func(id byte, s string) {
		header := [8]byte{id}
		binary.BigEndian.PutUint32(header[4:], uint32(len(s)))
		buf.Write(header[:])
		buf.WriteString(s)
	}
	frame(1, ts+"par")
	frame(2, ts+"error\n")
	frame(1, "tial\n"+ts+"last")
	var events []string
	emit := func(e Event) error { events = append(events, e.Stream+"/"+e.Message); return nil }
	require.NoError(t, ReadLogs(&buf, false, Event{}, emit))
	require.NoError(t, ReadLogs(strings.NewReader(ts+"tty\r\n"), true, Event{}, emit))
	require.Equal(t, []string{"stderr/error", "stdout/partial", "stdout/last", "tty/tty"}, events)
	require.Error(t, ReadLogs(strings.NewReader("bad"), false, Event{}, emit))
	require.Error(t, ReadLogs(strings.NewReader("bad"), true, Event{}, emit))
}

func TestPublishConfinedAndAtomic(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	outside := t.TempDir()
	require.NoError(t, os.Symlink(outside, dir+"/external"))
	h, err := OpenHost(t.Context(), dir, "")
	require.NoError(t, err)
	require.False(t, h.Available())
	require.NoError(t, os.Remove(dir+"/external"))
	h.measure()
	write := func(emit func([]byte) error) error { return emit([]byte("hello")) }
	require.ErrorIs(t, h.Publish(t.Context(), "../escape", write), ErrStorage)
	require.NoError(t, os.Symlink(outside, dir+"/link"))
	require.ErrorIs(t, h.Publish(t.Context(), "link/escape", write), ErrStorage)
	require.NoFileExists(t, outside+"/escape")
	require.NoError(t, h.Publish(t.Context(), "a/b", write))
	data, err := os.ReadFile(dir + "/a/b")
	require.NoError(t, err)
	require.Equal(t, "hello", string(data))
	err = h.Publish(t.Context(), "error", func(emit func([]byte) error) error {
		require.NoError(t, emit([]byte("partial")))
		return errors.New("reader failure")
	})
	require.Error(t, err)
	require.NoFileExists(t, dir+"/error")
	require.NoFileExists(t, dir+"/error.partial")
}

func TestActivationGuards(t *testing.T) {
	c := Config{Destinations: []Destination{{"d", "test", "S3"}}, Rules: []Rule{{ID: "rule", SourceID: "src", Definition: Definition{DestinationID: "d"}}}}
	change := Change{ID: "rule", SourceID: "src", Actor: 1, Action: "start"}
	require.ErrorIs(t, c.apply(change, "", nil, true), ErrInvalid)
	c.Destinations[0].Kind = "Host"
	require.ErrorIs(t, c.apply(change, "", nil, false), ErrInvalid)
	require.NoError(t, c.apply(change, "", nil, true))
	require.NotZero(t, c.Rules[0].EnabledAt)
	change.Version++
	change.Action = "delete"
	require.ErrorIs(t, c.apply(change, "", nil, true), ErrInvalid)
	change.Action = "stop"
	require.NoError(t, c.apply(change, "", nil, true))
	require.Zero(t, c.Rules[0].EnabledBy)
}

func TestVectorFileSink(t *testing.T) {
	binary := os.Getenv("TEST_VECTOR_BINARY")
	if binary == "" {
		t.Skip("set TEST_VECTOR_BINARY to run with Vector")
	}
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0700))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	host, err := OpenHost(ctx, dir, binary)
	require.NoError(t, err)
	require.NoError(t, host.Start())
	for _, codec := range []string{"CSV", "TSV", "JSONL"} {
		d := sampleDefinition()
		d.Format.Codec = codec
		event, err := d.Encode(Event{Message: `{"status":200,"message":"Hà Nội, \"ok\"","done":false}`})
		require.NoError(t, err)
		if codec == "JSONL" {
			require.True(t, json.Valid(event))
		}
		file := "app/v1/01." + strings.ToLower(codec)
		require.NoError(t, host.Send(file, event))
		require.NoError(t, host.Send(file, event))
		require.Eventually(t, func() bool {
			data, err := os.ReadFile(dir + "/" + file)
			return err == nil && bytes.Equal(bytes.Repeat(event, 2), data)
		}, 10*time.Second, 100*time.Millisecond)
	}
}
