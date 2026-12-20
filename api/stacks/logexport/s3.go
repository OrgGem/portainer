package logexport

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
	portainer "github.com/portainer/portainer/api"
	"github.com/segmentio/encoding/json"
)

// S3Target comes exclusively from the operator's catalog. Clients only select
// its name and approve the fingerprint of the exact destination they saw.
type S3Target struct {
	EnvironmentID                portainer.EndpointID
	Name, Bucket, Region, Prefix string
	BatchSeconds                 int `json:",omitempty"`
	BatchMiB                     int `json:",omitempty"`
}

var bucketPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$`)
var regionPattern = regexp.MustCompile(`^[a-z]{2}(-[a-z]+){1,3}-[0-9]+$`)

func ParseCatalog(raw string) ([]S3Target, error) {
	if raw == "" {
		return nil, nil
	}
	d := json.NewDecoder(strings.NewReader(raw))
	d.DisallowUnknownFields()
	var catalog []S3Target
	if len(raw) > 65536 || d.Decode(&catalog) != nil || !errors.Is(d.Decode(new(any)), io.EOF) || len(catalog) > 128 {
		return nil, ErrInvalid
	}
	seen := map[string]bool{}
	for _, v := range catalog {
		k := fmt.Sprintf("%d/%s", v.EnvironmentID, strings.ToLower(v.Name))
		if v.BatchSeconds < 0 || v.BatchSeconds > 300 || v.BatchMiB < 0 || v.BatchMiB > 10 {
			return nil, ErrInvalid
		}
		if seen[k] || v.EnvironmentID < 1 || !label.MatchString(v.Name) || !bucketPattern.MatchString(v.Bucket) || net.ParseIP(v.Bucket) != nil || strings.HasPrefix(v.Bucket, "xn--") || strings.HasSuffix(v.Bucket, "-s3alias") || strings.HasSuffix(v.Bucket, "--x-s3") || !regionPattern.MatchString(v.Region) || len(v.Region) > 63 || len(v.Prefix) > 160 {
			return nil, ErrInvalid
		}
		for s := range strings.SplitSeq(v.Prefix, "/") {
			if !segment.MatchString(s) {
				return nil, ErrInvalid
			}
		}
		seen[k] = true
	}
	return catalog, nil
}

// Batch tuning never moves objects or changes approval of the bucket and prefix.
func (t S3Target) WithDefaults() S3Target {
	if t.BatchSeconds == 0 {
		t.BatchSeconds = 300
	}
	if t.BatchMiB == 0 {
		t.BatchMiB = 10
	}
	return t
}
func (t S3Target) Fingerprint() string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%d/%s/%s/%s/%s", t.EnvironmentID, t.Name, t.Bucket, t.Region, t.Prefix))))
}
func (t S3Target) Root(id string) string {
	return fmt.Sprintf("%s/env-%d/s3-%s/", t.Prefix, t.EnvironmentID, id)
}
func (c Config) ArchiveRule(r Rule) bool {
	id := r.Definition.DestinationID
	return c.S3Bindings[id] != "" && slices.ContainsFunc(c.Destinations, func(d Destination) bool { return d.ID == id && d.Kind == "S3" })
}

func (c Config) S3Target(catalog []S3Target, env portainer.EndpointID, id string) (S3Target, bool) {
	for _, v := range catalog {
		if v.EnvironmentID == env && v.Fingerprint() == c.S3Bindings[id] {
			return v, true
		}
	}
	return S3Target{}, false
}

func ContentType(ext string) string {
	return map[string]string{"json": "application/json", "jsonl": "application/x-ndjson", "csv": "text/csv", "tsv": "text/tab-separated-values", "log": "text/plain"}[ext]
}

// The Go SDK and Vector use the same workload identity. Do not fall back to
// static keys, named profiles or arbitrary S3 endpoints from the environment.
func (t S3Target) Client(ctx context.Context) (*s3.Client, error) {
	cfg, err := config.LoadDefaultConfig(ctx, config.WithRegion(t.Region))
	if err != nil {
		return nil, ErrStorage
	}
	source, ok := cfg.Credentials.(aws.CredentialProviderSource)
	if !ok || len(source.ProviderSources()) == 0 {
		return nil, ErrStorage
	}
	for _, s := range source.ProviderSources() {
		switch s {
		case aws.CredentialSourceHTTP, aws.CredentialSourceIMDS, aws.CredentialSourceEnvVarsSTSWebIDToken, aws.CredentialSourceSTSAssumeRoleWebID:
		default:
			return nil, ErrStorage
		}
	}
	cred, err := cfg.Credentials.Retrieve(ctx)
	if err != nil || !cred.CanExpire || !cred.HasKeys() || cred.SessionToken == "" || cred.Expired() {
		return nil, ErrStorage
	}
	return s3.NewFromConfig(cfg, func(o *s3.Options) { o.BaseEndpoint = nil }), nil
}

type S3Writer interface {
	PutObject(context.Context, *s3.PutObjectInput, ...func(*s3.Options)) (*s3.PutObjectOutput, error)
}

// PublishS3 compresses a bounded manual export before one conditional PUT.
// The callback rechecks approval and the saved rule after reading the source.
func PublishS3(ctx context.Context, client S3Writer, t S3Target, id, key, ext string, write func(func([]byte) error) error) error {
	if !destinationID.MatchString(id) || ContentType(ext) == "" || !strings.HasPrefix(key, t.Root(id)+"manual/") || !strings.HasSuffix(key, "."+ext+".gz") || len(key) > 1024 {
		return ErrInvalid
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	n := 0
	err := write(func(b []byte) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		n += len(b)
		if n > MaxJobBytes {
			return ErrLimit
		}
		_, e := zw.Write(b)
		return e
	})
	if err != nil {
		return err
	}
	if err = zw.Close(); err != nil {
		return err
	}
	_, err = client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: aws.String(t.Bucket), Key: aws.String(key), Body: bytes.NewReader(buf.Bytes()), ContentLength: aws.Int64(int64(buf.Len())),
		ContentType: aws.String(ContentType(ext)), ContentEncoding: aws.String("gzip"), IfNoneMatch: aws.String("*"),
	})
	if err != nil {
		return ErrStorage
	}
	return nil
}

type LifecycleStatus struct {
	Versioning, ObjectLock, Lifecycle string
	Rules                             []Expiration
}
type Expiration struct {
	Prefix               string
	Days, NoncurrentDays int32
}

func code(err error) string {
	if api, ok := errors.AsType[smithy.APIError](err); ok {
		return api.ErrorCode()
	}
	return ""
}

// Only unconditional, enabled prefix rules can be represented by a day count.
// Tagged, date-based, size-dependent and narrower rules require bucket review.
func (t S3Target) Inspect(ctx context.Context, client *s3.Client, id string) LifecycleStatus {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out := LifecycleStatus{Versioning: "Unknown", ObjectLock: "Unknown", Lifecycle: "Unknown", Rules: []Expiration{}}
	b := aws.String(t.Bucket)
	if v, e := client.GetBucketVersioning(ctx, &s3.GetBucketVersioningInput{Bucket: b}); e == nil {
		out.Versioning = string(v.Status)
		if out.Versioning == "" {
			out.Versioning = "Disabled"
		}
	}
	l, e := client.GetObjectLockConfiguration(ctx, &s3.GetObjectLockConfigurationInput{Bucket: b})
	if e == nil && l.ObjectLockConfiguration != nil {
		out.ObjectLock = string(l.ObjectLockConfiguration.ObjectLockEnabled)
	} else if code(e) == "ObjectLockConfigurationNotFoundError" {
		out.ObjectLock = "Disabled"
	}
	lc, err := client.GetBucketLifecycleConfiguration(ctx, &s3.GetBucketLifecycleConfigurationInput{Bucket: b})
	if code(err) == "NoSuchLifecycleConfiguration" {
		out.Lifecycle = "No policy"
	}
	if err != nil {
		return out
	}
	out.Lifecycle = "Checked"
	for _, r := range lc.Rules {
		if r.Status != "Enabled" {
			continue
		}
		prefix := aws.ToString(r.Prefix)
		if f := r.Filter; f != nil {
			if f.And != nil || f.Tag != nil || f.ObjectSizeGreaterThan != nil || f.ObjectSizeLessThan != nil {
				continue
			}
			prefix = aws.ToString(f.Prefix)
		}
		for _, kind := range []string{"continuous/", "manual/"} {
			if !strings.HasPrefix(t.Root(id)+kind, prefix) {
				continue
			}
			v := Expiration{Prefix: kind}
			if r.Expiration != nil {
				v.Days = aws.ToInt32(r.Expiration.Days)
			}
			if nc := r.NoncurrentVersionExpiration; nc != nil && nc.NewerNoncurrentVersions == nil {
				v.NoncurrentDays = aws.ToInt32(nc.NoncurrentDays)
			}
			if v.Days > 0 || v.NoncurrentDays > 0 {
				out.Rules = append(out.Rules, v)
			}
		}
	}
	return out
}
