package logexport

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/require"
)

var archiveTarget = S3Target{EnvironmentID: 1, Name: "Archive", Bucket: "test-log-archive", Region: "us-east-1", Prefix: "prod/test"}

func TestArchiveScope(t *testing.T) {
	for _, raw := range []string{
		`[{"EnvironmentID":1,"Name":"Archive","Region":"us-east-1","Bucket":"abc","Prefix":"a/../b"}]`,
		`[{"EnvironmentID":1,"Name":"Archive","Region":"us-east-1","Bucket":"abc","Prefix":"a","Endpoint":"other"}]`,
		`[{"EnvironmentID":1,"Name":"Archive","Region":"us-east-1","Bucket":"abc","Prefix":"{{user}}"}]`,
	} {
		_, err := ParseCatalog(raw)
		require.ErrorIs(t, err, ErrInvalid)
	}
	c := Config{Destinations: []Destination{{testHost, "archive", "S3"}}, Rules: []Rule{{ID: "r", SourceID: "s", Definition: Definition{DestinationID: testHost}}}}
	change := Change{Action: "bind-s3", ID: testHost, Binding: archiveTarget.Fingerprint()}
	require.ErrorIs(t, c.apply(change, "", nil, true), ErrInvalid)
	change.ApprovedBinding = change.Binding
	require.ErrorIs(t, c.apply(change, "", nil, false), ErrInvalid)
	require.NoError(t, c.apply(change, "", nil, true))
	catalog := []S3Target{archiveTarget}
	_, ok := c.S3Target(catalog, 2, testHost)
	require.False(t, ok)
	_, ok = c.S3Target(catalog, 1, testHost)
	require.True(t, ok)
	catalog[0].Bucket = "another"
	_, ok = c.S3Target(catalog, 1, testHost)
	require.False(t, ok)
	require.NoError(t, c.apply(Change{Actor: 1, Action: "start", SourceID: "s", ID: "r", Version: 1}, "", nil, true))
	change.Version = 2
	require.ErrorIs(t, c.apply(change, "", nil, true), ErrInvalid)
}

func mockArchiveClient(url string) *s3.Client {
	return s3.New(s3.Options{Region: "us-east-1", Credentials: credentials.NewStaticCredentialsProvider("local", "fake", ""), UsePathStyle: true, BaseEndpoint: aws.String(url)})
}

func TestManualArchiveAndLifecycle(t *testing.T) {
	target := archiveTarget
	prefix := target.Root(testHost)
	key := prefix + "manual/stack-2/sample/file.csv.gz"
	seen := make(chan string, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "PUT":
			if r.URL.Path != "/"+target.Bucket+"/"+key || r.Header.Get("Content-Encoding") != "gzip" || r.Header.Get("Content-Type") != "text/csv" || r.Header.Get("If-None-Match") != "*" {
				w.WriteHeader(400)
				return
			}
			z, e := gzip.NewReader(r.Body)
			if e != nil {
				w.WriteHeader(400)
				return
			}
			data, _ := io.ReadAll(z)
			_ = z.Close()
			seen <- string(data)
		case r.URL.Query().Has("lifecycle"):
			_, _ = io.WriteString(w, "<LifecycleConfiguration><Rule><Status>Enabled</Status><Filter><Prefix>"+prefix+"manual/</Prefix></Filter><Expiration><Days>7</Days></Expiration><NoncurrentVersionExpiration><NoncurrentDays>14</NoncurrentDays></NoncurrentVersionExpiration></Rule><Rule><Status>Enabled</Status><Filter><Prefix>other/</Prefix></Filter><Expiration><Days>2</Days></Expiration></Rule></LifecycleConfiguration>")
		case r.URL.Query().Has("versioning"):
			_, _ = io.WriteString(w, "<VersioningConfiguration><Status>Enabled</Status></VersioningConfiguration>")
		case r.URL.Query().Has("object-lock"):
			_, _ = io.WriteString(w, "<ObjectLockConfiguration><ObjectLockEnabled>Enabled</ObjectLockEnabled></ObjectLockConfiguration>")
		default:
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	client := mockArchiveClient(server.URL)
	put := func(write func(func([]byte) error) error) error {
		return PublishS3(t.Context(), client, target, testHost, key, "csv", write)
	}
	require.Error(t, put(func(func([]byte) error) error { return errors.New("revoked") }))
	require.Empty(t, seen)
	require.NoError(t, put(func(w func([]byte) error) error { return w([]byte("hello,world\n")) }))
	require.Equal(t, "hello,world\n", <-seen)
	report := target.Inspect(t.Context(), client, testHost)
	require.Equal(t, "Enabled", report.Versioning)
	require.Equal(t, "Enabled", report.ObjectLock)
	require.Equal(t, []Expiration{{"manual/", 7, 14}}, report.Rules)
}

func TestVectorArchive(t *testing.T) {
	binary := os.Getenv("TEST_VECTOR_BINARY")
	if binary == "" {
		t.Skip("set TEST_VECTOR_BINARY to run with Vector")
	}
	type object struct {
		path, media, encoding string
		body                  []byte
	}
	host := retentionHost(t)
	host.binary = binary
	require.NoError(t, host.Start())
	event := Event{Message: `{"status":201,"done":true,"message":"Hà Nội, updated","password":"do-not-export"}`}
	local := sampleDefinition()
	local.Format.Codec = "JSONL"
	expected, err := local.Encode(event)
	require.NoError(t, err)
	var requests atomic.Int32
	uploads := make(chan object, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "PUT" {
			w.WriteHeader(405)
			return
		}
		if requests.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		body, _ := io.ReadAll(r.Body)
		uploads <- object{r.URL.Path, r.Header.Get("Content-Type"), r.Header.Get("Content-Encoding"), body}
	}))
	defer server.Close()
	engine := NewFilterEngine(t.Context(), binary)
	for _, ext := range []string{"jsonl", "csv", "tsv", "log"} {
		sink := archiveTarget.vectorConfig(testHost, ext)
		sink["endpoint"] = server.URL
		sink["force_path_style"] = true
		// Local dummy credentials only. The production catalog cannot set endpoints or credentials.
		a, err := startArchive(t.Context(), binary, sink, []string{"AWS_ACCESS_KEY_ID=local", "AWS_SECRET_ACCESS_KEY=fake", "AWS_EC2_METADATA_DISABLED=true", "VECTOR_LOG=error"})
		require.NoError(t, err)
		def := sampleDefinition()
		def.Format.Codec = strings.ToUpper(ext)
		if ext == "log" {
			def.Format.Fields = []Field{{Source: "message", Name: "line", Type: "string", Enabled: true}}
		}
		def.Filter = &Filter{"AND", []Condition{{"app.status", "equals", "201"}}}
		_, err = def.EncodeWithFilter(Event{Message: `{"status":503}`}, engine)
		require.ErrorIs(t, err, ErrFiltered)
		line, err := def.EncodeWithFilter(event, engine)
		require.NoError(t, err)
		require.NotContains(t, string(line), "do-not-export")
		require.NoError(t, host.Send("app/"+ext+"/01.jsonl", expected))
		require.NoError(t, a.Send("stack-1/access/2026/12/13/00", line))
		a.Close(true)
		select {
		case <-a.done:
		case <-time.After(12 * time.Second):
			t.Fatal("Vector never flushed")
		}
		require.Eventually(t, func() bool {
			b, err := os.ReadFile(host.path + "/app/" + ext + "/01.jsonl")
			return err == nil && bytes.Equal(expected, b)
		}, 5*time.Second, 50*time.Millisecond)
		require.False(t, a.Failed())
		require.Len(t, uploads, 1)
		o := <-uploads
		require.True(t, strings.HasPrefix(o.path, "/"+archiveTarget.Bucket+"/"+archiveTarget.Root(testHost)+"continuous/stack-1/access/2026/12/13/00/"), o.path)
		require.True(t, strings.HasSuffix(o.path, "."+ext+".gz"), o.path)
		require.Equal(t, ContentType(ext), o.media)
		require.Equal(t, "gzip", o.encoding)
		z, err := gzip.NewReader(bytes.NewReader(o.body))
		require.NoError(t, err)
		decoded, err := io.ReadAll(z)
		require.NoError(t, err)
		require.Equal(t, line, decoded)
		if ext == "log" {
			require.Equal(t, "Hà Nội, updated\n", string(decoded))
		}
		require.NoError(t, z.Close())
	}
	require.EqualValues(t, 5, requests.Load())
}

func TestPlainLogArchive(t *testing.T) {
	require.Equal(t, "text/plain", ContentType("log"))
	sink := archiveTarget.vectorConfig(testHost, "log")
	require.Equal(t, "text/plain", sink["content_type"])
	require.Equal(t, "log.gz", sink["filename_extension"])
}

func TestArchiveBatchPolicy(t *testing.T) {
	const target = `[{"EnvironmentID":1,"Name":"Archive","Region":"us-east-1","Bucket":"test-log-archive","Prefix":"prod/test",`
	for _, bad := range []string{`"BatchSeconds":-1`, `"BatchSeconds":301`, `"BatchMiB":11`, `"BatchMiB":-1`, `"BatchSeconds":1.1`, `"AccessKey":"bad"`} {
		_, err := ParseCatalog(target + bad + "}]")
		require.ErrorIs(t, err, ErrInvalid)
	}
	c, err := ParseCatalog(target + `"BatchSeconds":2,"BatchMiB":1}]`)
	require.NoError(t, err)
	require.Equal(t, archiveTarget.Fingerprint(), c[0].Fingerprint())
	require.Equal(t, map[string]any{"max_bytes": 1 << 20, "timeout_secs": 2}, c[0].vectorConfig(testHost, "jsonl")["batch"])
	require.Equal(t, map[string]any{"max_bytes": 10 << 20, "timeout_secs": 300}, archiveTarget.vectorConfig(testHost, "jsonl")["batch"])
}
