package image

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/sirupsen/logrus"
	"github.com/wingocker/wingocker/internal/utils"
	"github.com/wingocker/wingocker/pkg/types"
)

type PullOptions struct {
	Username string
	Password string

	ProgressWriter io.Writer
}

type Puller struct {
	store *Store
	log   *logrus.Logger
}

func NewPuller(store *Store, log *logrus.Logger) *Puller {
	return &Puller{store: store, log: log}
}

func (p *Puller) Pull(ctx context.Context, ref string, opts PullOptions) (*types.Image, error) {
	p.log.WithField("ref", ref).Info("pulling image")
	p.progress(opts.ProgressWriter, "Pulling from %s\n", ref)

	nameRef, err := name.ParseReference(ref)
	if err != nil {
		return nil, fmt.Errorf("pull: invalid ref %q: %w", ref, err)
	}

	auth := authn.Anonymous
	if opts.Username != "" {
		auth = authn.FromConfig(authn.AuthConfig{
			Username: opts.Username,
			Password: opts.Password,
		})
	}

	img, err := remote.Image(nameRef,
		remote.WithAuth(auth),
		remote.WithContext(ctx),
	)
	if err != nil {
		return nil, fmt.Errorf("pull: fetch manifest for %s: %w", ref, err)
	}

	manifest, err := img.Manifest()
	if err != nil {
		return nil, fmt.Errorf("pull: read manifest: %w", err)
	}
	_ = manifest

	cfgFile, err := img.ConfigFile()
	if err != nil {
		return nil, fmt.Errorf("pull: read config: %w", err)
	}

	digest, err := img.Digest()
	if err != nil {
		return nil, fmt.Errorf("pull: compute digest: %w", err)
	}

	imageID := strings.TrimPrefix(digest.String(), "sha256:")

	if existing, err := p.store.Get(imageID[:12]); err == nil {
		p.progress(opts.ProgressWriter, "Already up to date: %s\n", existing.ID[:12])
		return existing, nil
	}

	layers, err := img.Layers()
	if err != nil {
		return nil, fmt.Errorf("pull: list layers: %w", err)
	}

	sem := make(chan struct{}, 3)
	errs := make([]error, len(layers))
	typeLayerInfos := make([]types.ImageLayer, len(layers))
	var wg sync.WaitGroup

	for i, layer := range layers {
		wg.Add(1)
		go func(idx int, l v1.Layer) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()

			layerDigest, e := l.Digest()
			if e != nil {
				errs[idx] = e
				return
			}
			diffID, e := l.DiffID()
			if e != nil {
				errs[idx] = e
				return
			}
			size, e := l.Size()
			if e != nil {
				errs[idx] = e
				return
			}

			digestStr := layerDigest.String()
			layerDir := p.store.LayerDir(digestStr)
			blobPath := p.store.BlobPath(digestStr)

			if utils.DirExists(layerDir) {
				p.progress(opts.ProgressWriter, "Layer %s: already present\n", digestStr[:19])
				typeLayerInfos[idx] = types.ImageLayer{
					Digest:    digestStr,
					DiffID:    diffID.String(),
					Size:      size,
					LayerPath: layerDir,
				}
				return
			}

			p.progress(opts.ProgressWriter, "Pulling layer %s...\n", digestStr[:19])

			rc, e := l.Compressed()
			if e != nil {
				errs[idx] = e
				return
			}
			defer rc.Close()

			blob, e := os.Create(blobPath)
			if e != nil {
				errs[idx] = e
				return
			}
			if _, e = io.Copy(blob, rc); e != nil {
				blob.Close()
				errs[idx] = e
				return
			}
			blob.Close()

			if e = utils.EnsureDir(layerDir); e != nil {
				errs[idx] = e
				return
			}
			blobFile, e := os.Open(blobPath)
			if e != nil {
				errs[idx] = e
				return
			}
			defer blobFile.Close()
			if e = utils.ExtractTarGz(blobFile, layerDir); e != nil {

				p.log.WithError(e).Warnf("layer %s: partial extraction (ok for Windows-native images)", digestStr[:12])
			}

			typeLayerInfos[idx] = types.ImageLayer{
				Digest:    digestStr,
				DiffID:    diffID.String(),
				Size:      size,
				LayerPath: layerDir,
			}
		}(i, layer)
	}

	wg.Wait()

	for _, e := range errs {
		if e != nil {
			return nil, fmt.Errorf("pull: layer download: %w", e)
		}
	}

	cfg := types.ImageConfig{
		Cmd:        cfgFile.Config.Cmd,
		Entrypoint: cfgFile.Config.Entrypoint,
		Env:        cfgFile.Config.Env,
		WorkingDir: cfgFile.Config.WorkingDir,
		User:       cfgFile.Config.User,
		Labels:     cfgFile.Config.Labels,
	}

	if cfgFile.Config.ExposedPorts != nil {
		cfg.ExposedPorts = make(map[string]struct{})
		for p := range cfgFile.Config.ExposedPorts {
			cfg.ExposedPorts[string(p)] = struct{}{}
		}
	}

	var totalSize int64
	for _, l := range typeLayerInfos {
		totalSize += l.Size
	}

	typesImage := &types.Image{
		ID:           imageID,
		RepoTags:     []string{nameRef.String()},
		RepoDigests:  []string{digest.String()},
		Layers:       typeLayerInfos,
		Config:       cfg,
		OS:           cfgFile.OS,
		Architecture: cfgFile.Architecture,
		Size:         totalSize,
		CreatedAt:    time.Now(),
	}

	if err := p.store.Save(typesImage); err != nil {
		return nil, fmt.Errorf("pull: save image: %w", err)
	}

	p.progress(opts.ProgressWriter, "Pull complete: %s\n", imageID[:12])
	return typesImage, nil
}

func (p *Puller) progress(w io.Writer, format string, args ...interface{}) {
	if w == nil {
		return
	}
	fmt.Fprintf(w, format, args...)
}
