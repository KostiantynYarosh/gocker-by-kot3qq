//go:build linux

package agent

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

// OverlayMount represents a mounted overlayfs for one container.
//
// overlayfs stacks read-only image layers (lowerdir) under a single writable
// layer (upperdir) and presents the merged view at mergeddir:
//
//	lowerdir = /var/lib/wingocker/layers/<layerN>:...:<layer0>   (image, read-only)
//	upperdir = /var/lib/wingocker/containers/<id>/upper          (container writes)
//	workdir  = /var/lib/wingocker/containers/<id>/work           (kernel scratch)
//	merged   = /var/lib/wingocker/containers/<id>/merged         (rootfs used by runc)
type OverlayMount struct {
	ContainerID string
	MergedDir   string // path passed to runc as the container rootfs
	UpperDir    string
	WorkDir     string
	LowerDirs   []string // ordered lowest→highest layer
}

// PrepareOverlay creates the overlay directories and mounts them.
// lowerDirs should be ordered with the base image layer first.
func PrepareOverlay(containerDir string, id string, lowerDirs []string) (*OverlayMount, error) {
	upper := filepath.Join(containerDir, "upper")
	work := filepath.Join(containerDir, "work")
	merged := filepath.Join(containerDir, "merged")

	for _, d := range []string{upper, work, merged} {
		if err := os.MkdirAll(d, 0755); err != nil {
			return nil, fmt.Errorf("overlay: mkdir %s: %w", d, err)
		}
	}

	// overlayfs lowerdir is colon-separated, highest priority first.
	lowerOpt := joinLowerDirs(lowerDirs)

	mountOpts := fmt.Sprintf(
		"lowerdir=%s,upperdir=%s,workdir=%s",
		lowerOpt, upper, work,
	)

	// Use syscall.Mount directly — bypasses busybox mount which may not support
	// all overlayfs options. Falls back to the mount binary on syscall error.
	if err := syscall.Mount("overlay", merged, "overlay", 0, mountOpts); err != nil {
		// Fallback: try the mount binary (may give a better error message).
		cmd := exec.Command("mount", "-t", "overlay", "overlay", "-o", mountOpts, merged)
		if out, err2 := cmd.CombinedOutput(); err2 != nil {
			return nil, fmt.Errorf("overlay: mount: %w\n%s", err, out)
		}
	}

	return &OverlayMount{
		ContainerID: id,
		MergedDir:   merged,
		UpperDir:    upper,
		WorkDir:     work,
		LowerDirs:   lowerDirs,
	}, nil
}

// Unmount unmounts the overlay and removes the container directory.
func (o *OverlayMount) Unmount() error {
	cmd := exec.Command("umount", o.MergedDir)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("overlay: umount: %w\n%s", err, out)
	}
	return nil
}

// Remove unmounts and deletes all overlay directories for this container.
func (o *OverlayMount) Remove(containerDir string) error {
	if err := o.Unmount(); err != nil {
		// Log but continue — the directory cleanup is more important.
		_ = err
	}
	return os.RemoveAll(containerDir)
}

// joinLowerDirs returns the colon-separated lowerdir string with layers in
// highest-priority-first order (last layer in slice = highest priority).
func joinLowerDirs(layers []string) string {
	// Reverse: overlayfs wants highest priority first.
	result := ""
	for i := len(layers) - 1; i >= 0; i-- {
		if i < len(layers)-1 {
			result += ":"
		}
		result += layers[i]
	}
	return result
}
