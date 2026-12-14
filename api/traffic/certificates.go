package traffic

import (
	"archive/tar"
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/containerd/errdefs"
	"github.com/docker/docker/api/types/container"
	portainer "github.com/portainer/portainer/api"
)

// Operators provision PEM bundles out of band. The selector, state and helper
// job contain only public metadata. Keep old bundles for revision rollback.
type Certificate struct {
	ID, Name          string
	Names             []string
	Expires           int64
	Expired, Expiring bool
}

func certificateDir(id portainer.EndpointID) string {
	root := os.Getenv("PORTAINER_TRAFFIC_CERT_DIR")
	if !filepath.IsAbs(root) {
		return ""
	}
	return filepath.Join(root, strconv.Itoa(int(id)))
}

func readBundle(dir, name string) (Certificate, []byte, error) {
	var zero Certificate
	path := filepath.Join(dir, name)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > 128<<10 {
		return zero, nil, errors.New("expected a private regular PEM bundle")
	}
	f, err := os.Open(path)
	if err != nil {
		return zero, nil, errors.New("unable to open certificate")
	}
	defer f.Close()
	pem, err := io.ReadAll(io.LimitReader(f, (128<<10)+1))
	if err != nil || len(pem) > 128<<10 {
		return zero, nil, errors.New("unable to read certificate")
	}
	pair, err := tls.X509KeyPair(pem, pem)
	if err != nil || pair.Leaf == nil || len(pair.Leaf.DNSNames) == 0 || time.Now().Before(pair.Leaf.NotBefore) {
		return zero, nil, errors.New("invalid certificate or key")
	}
	sum := sha256.New()
	for _, der := range pair.Certificate {
		sum.Write(der)
	}
	return Certificate{ID: fmt.Sprintf("%x", sum.Sum(nil)), Name: name, Names: pair.Leaf.DNSNames, Expires: pair.Leaf.NotAfter.Unix(), Expired: time.Until(pair.Leaf.NotAfter) <= 0, Expiring: time.Until(pair.Leaf.NotAfter) < 30*24*time.Hour}, pem, nil
}

func certificates(id portainer.EndpointID) []Certificate {
	dir := certificateDir(id)
	if dir == "" {
		return nil
	}
	files, _ := os.ReadDir(dir)
	var out []Certificate
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".pem") {
			continue
		}
		c, _, err := readBundle(dir, f.Name())
		if err == nil && !slices.ContainsFunc(out, func(old Certificate) bool { return old.ID == c.ID }) {
			out = append(out, c)
		}
	}
	return out
}

func (e engine) stageCertificates(p Pair, rev Revision, preview bool) error {
	if _, err := tlsBindings(rev); err != nil {
		return err
	}
	if !slices.ContainsFunc(rev.Routes, func(r Route) bool { return !r.Disabled && r.Certificate != "" }) {
		return nil
	}
	if p.HTTPSPort != rev.HTTPSPort || p.HTTPSPort == 0 {
		return errors.New("HTTPS listener does not match this revision")
	}
	catalog := certificates(e.ep.ID)
	loaded := map[string]tls.Certificate{}
	var buf bytes.Buffer
	archive := tar.NewWriter(&buf)
	for _, r := range rev.Routes {
		if r.Disabled || r.Certificate == "" {
			continue
		}
		key, ok := loaded[r.Certificate]
		if !ok {
			i := slices.IndexFunc(catalog, func(c Certificate) bool { return c.ID == r.Certificate })
			if i < 0 {
				return errors.New("certificate unavailable, restore the pinned PEM bundle or select a replacement")
			}
			c, pem, err := readBundle(certificateDir(e.ep.ID), catalog[i].Name)
			if err != nil || c.ID != r.Certificate || c.Expires <= time.Now().Unix() {
				return errors.New("certificate changed or expired")
			}
			key, err = tls.X509KeyPair(pem, pem)
			if err != nil {
				return errors.New("unusable certificate")
			}
			loaded[c.ID] = key
			if !preview {
				// Never rewrite an active file. The digest covers the complete public chain.
				if stat, err := e.ContainerStatPath(e.Context, p.API, "/conf/ssl/"+c.ID+".pem"); err != nil {
					if !errdefs.IsNotFound(err) {
						return errors.New("cannot check TLS storage")
					}
					if err = archive.WriteHeader(&tar.Header{Name: c.ID + ".pem", Mode: 0600, Size: int64(len(pem))}); err != nil {
						return err
					}
					if _, err = archive.Write(pem); err != nil {
						return err
					}
				} else if !stat.Mode.IsRegular() {
					return errors.New("unexpected TLS storage entry")
				}
			}
		}
		if key.Leaf.VerifyHostname(r.Host) != nil {
			return errors.New("certificate does not cover " + r.Host)
		}
	}
	for _, r := range rev.Routes {
		if r.Disabled || r.Certificate == "" {
			continue
		}
		for id, other := range loaded {
			if id != r.Certificate && other.Leaf.VerifyHostname(r.Host) == nil {
				return errors.New("overlapping SNI certificates")
			}
		}
	}
	if preview || buf.Len() == 0 {
		return nil
	}
	if archive.Close() != nil || e.CopyToContainer(e.Context, p.API, "/conf/ssl", &buf, container.CopyToContainerOptions{}) != nil {
		return errors.New("cannot stage certificate in the gateway configuration volume")
	}
	return nil
}
