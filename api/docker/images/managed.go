package images

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"github.com/docker/docker/api/types/image"
	"github.com/docker/docker/client"
	portainer "github.com/portainer/portainer/api"
	"github.com/portainer/portainer/api/dataservices"
)

func normalizeRegistryHost(raw string) string {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimPrefix(raw, "https://")
	raw = strings.TrimPrefix(raw, "http://")
	if host, _, ok := strings.Cut(raw, "/"); ok {
		raw = host
	}
	return strings.ToLower(raw)
}

func MatchManagedRegistry(parsed Image, registries []portainer.Registry) *portainer.Registry {
	domain := strings.ToLower(parsed.Domain)
	if domain == "" || domain == "docker.io" || domain == "index.docker.io" || domain == "registry-1.docker.io" {
		var fallback *portainer.Registry
		for i := range registries {
			reg := &registries[i]
			if !reg.Authentication || reg.Type != portainer.DockerHubRegistry {
				continue
			}
			if reg.Username != "" && strings.HasPrefix(parsed.Path, reg.Username+"/") {
				return reg
			}
			if fallback == nil {
				fallback = reg
			}
		}
		return fallback
	}
	for i := range registries {
		reg := &registries[i]
		if !reg.Authentication {
			continue
		}
		if normalizeRegistryHost(reg.URL) == domain {
			return reg
		}
	}
	return nil
}

func managedRegistryAuth(ds dataservices.DataStore, ref string) string {
	if ds == nil {
		return ""
	}
	parsed, err := ParseImage(ParseImageOptions{Name: ref})
	if err != nil {
		return ""
	}
	var registries []portainer.Registry
	if err := ds.ViewTx(func(tx dataservices.DataStoreTx) error {
		var err error
		registries, err = tx.Registry().ReadAll()
		return err
	}); err != nil {
		return ""
	}
	matched := MatchManagedRegistry(parsed, registries)
	if matched == nil {
		return ""
	}
	encoded, err := NewRegistryClient(ds).EncodedCertainRegistryAuth(matched)
	if err != nil {
		return ""
	}
	return encoded
}

func EnsureManagedImage(ctx context.Context, d *client.Client, ds dataservices.DataStore, ref string) error {
	if _, err := d.ImageInspect(ctx, ref); err == nil {
		return nil
	}
	return PullManagedImage(ctx, d, ds, ref)
}

func PullManagedImage(ctx context.Context, d *client.Client, ds dataservices.DataStore, ref string) error {
	pull := func(opts image.PullOptions) error {
		rd, err := d.ImagePull(ctx, ref, opts)
		if err != nil {
			return err
		}
		defer rd.Close()
		dec := json.NewDecoder(rd)
		for {
			var msg struct{ Error string }
			if err = dec.Decode(&msg); errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				return err
			}
			if msg.Error != "" {
				return errors.New("registry pull failed")
			}
		}
		_, err = d.ImageInspect(ctx, ref)
		return err
	}
	if auth := managedRegistryAuth(ds, ref); auth != "" {
		if err := pull(image.PullOptions{RegistryAuth: auth}); err == nil {
			return nil
		} else if err2 := pull(image.PullOptions{}); err2 != nil {
			return err
		}
		return nil
	}
	return pull(image.PullOptions{})
}
