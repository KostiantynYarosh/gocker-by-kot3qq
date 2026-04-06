//go:build linux

package agent

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

type OverlayMount struct {
	ContainerID string
	MergedDir   string
	UpperDir    string
	WorkDir     string
	LowerDirs   []string
}

func PrepareOverlay(containerDir string, id string, lowerDirs []string) (*OverlayMount, error) {
	upper := filepath.Join(containerDir, "upper")
	work := filepath.Join(containerDir, "work")
	merged := filepath.Join(containerDir, "merged")

	for _, d := range []string{upper, work, merged} {
		if err := os.MkdirAll(d, 0755); err != nil {
			return nil, fmt.Errorf("overlay: mkdir %s: %w", d, err)
		}
	}

	lowerOpt := joinLowerDirs(lowerDirs)

	mountOpts := fmt.Sprintf(
		"lowerdir=%s,upperdir=%s,workdir=%s",
		lowerOpt, upper, work,
	)

	if err := syscall.Mount("overlay", merged, "overlay", 0, mountOpts); err != nil {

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

func (o *OverlayMount) Unmount() error {
	cmd := exec.Command("umount", o.MergedDir)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("overlay: umount: %w\n%s", err, out)
	}
	return nil
}

func (o *OverlayMount) Remove(containerDir string) error {
	if err := o.Unmount(); err != nil {

		_ = err
	}
	return os.RemoveAll(containerDir)
}

func joinLowerDirs(layers []string) string {

	result := ""
	for i := len(layers) - 1; i >= 0; i-- {
		if i < len(layers)-1 {
			result += ":"
		}
		result += layers[i]
	}
	return result
}
