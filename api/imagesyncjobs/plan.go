package imagesyncjobs

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/portainer/portainer/pkg/imagesync"
)

var errSwarm = errors.New("Agents of a Swarm are not supported, only standalone Docker hosts")

// target is what a plan reads once per destination.
type target struct {
	info   imagesync.Info
	images []imagesync.Image
}

func inspectTarget(ctx context.Context, host *Host) (target, error) {
	info, err := host.Engine.Info(ctx)
	if err != nil {
		return target{}, err
	}
	if host.Agent != "" && info.Swarm.LocalNodeState == "active" {
		return target{}, errSwarm
	}
	images, err := host.Engine.Images(ctx)
	if err != nil {
		return target{}, err
	}
	return target{info, images}, nil
}

// An image ID becomes part of a Docker API path.
var imageID = regexp.MustCompile(`^sha256:[a-zA-Z0-9]+$`)

// sourceImage reads a selected image and checks that the tags are its own.
func sourceImage(ctx context.Context, source *Host, selection ImageSelection) (*imagesync.Image, error) {
	if !imageID.MatchString(selection.ID) || len(selection.Tags) == 0 {
		return nil, errors.New("select a tagged image")
	}
	image, err := source.Engine.Image(ctx, selection.ID)
	if err != nil {
		return nil, err
	}
	if image == nil {
		return nil, errors.New("the image is no longer on the source host")
	}
	for _, tag := range selection.Tags {
		// A digest reference appears among the tags of some stores, but cannot
		// be given to a loaded image.
		if strings.Contains(tag, "@") || !slices.Contains(image.RepoTags, tag) {
			return nil, fmt.Errorf("the source image no longer has the tag %s", tag)
		}
	}
	return image, nil
}

// decide says what copying the image to the destination takes.
func decide(image *imagesync.Image, tags []string, to target, overwrite bool) (item Item, existing *imagesync.Image) {
	item = Item{Layers: len(image.RootFS.Layers), Size: image.Size}
	blocked := func(detail string) (Item, *imagesync.Image) {
		item.Action, item.Detail = ActionBlocked, detail
		return item, nil
	}
	if to.info.OSType != "" && (image.Os != to.info.OSType || image.Architecture != to.info.Arch()) {
		return blocked(fmt.Sprintf("the image is %s/%s, this host is %s/%s", image.Os, image.Architecture, to.info.OSType, to.info.Arch()))
	}
	identity := image.Identity()
	var missing []string
	for _, tag := range tags {
		named := false
		for i := range to.images {
			if slices.Contains(to.images[i].RepoTags, tag) {
				named = to.images[i].Identity() == identity
				if !named && !overwrite {
					return blocked(tag + " names another image on this host")
				}
			}
		}
		if !named {
			missing = append(missing, tag)
		}
	}
	for i := range to.images {
		if to.images[i].Identity() == identity {
			if len(missing) == 0 {
				item.Action, item.SharedLayers = ActionPresent, item.Layers
			} else {
				item.Action, item.SharedLayers = ActionTag, item.Layers
			}
			return item, &to.images[i]
		}
	}
	item.Action = ActionCopy
	if to.info.Classic() {
		item.SharedLayers = imagesync.SharedLayers(image, to.images)
	}
	return item, nil
}
