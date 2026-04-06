//go:build linux

package agent

import (
	"archive/tar"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

func extractTar(src io.Reader, destDir string) error {
	tr := tar.NewReader(src)

	links := map[string]string{}

	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("tar: next: %w", err)
		}

		cleanName := filepath.Clean(hdr.Name)
		if strings.HasPrefix(cleanName, "..") {
			continue
		}
		target := filepath.Join(destDir, cleanName)

		base := filepath.Base(cleanName)
		if base == ".wh..wh..opq" {

			dir := filepath.Dir(target)
			os.MkdirAll(dir, 0755)
			syscall.Setxattr(dir, "trusted.overlay.opaque", []byte("y"), 0)
			continue
		}
		if strings.HasPrefix(base, ".wh.") {

			realName := strings.TrimPrefix(base, ".wh.")
			whPath := filepath.Join(filepath.Dir(target), realName)
			os.MkdirAll(filepath.Dir(whPath), 0755)

			syscall.Mknod(whPath, syscall.S_IFCHR, 0)
			continue
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, os.FileMode(hdr.Mode)); err != nil {
				return err
			}
			os.Lchown(target, hdr.Uid, hdr.Gid)

		case tar.TypeReg, tar.TypeRegA:
			if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
				return err
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(hdr.Mode))
			if err != nil {
				return err
			}
			if _, err := io.Copy(f, tr); err != nil {
				f.Close()
				return err
			}
			f.Close()
			os.Lchown(target, hdr.Uid, hdr.Gid)
			links[hdr.Name] = target

		case tar.TypeSymlink:
			os.MkdirAll(filepath.Dir(target), 0755)
			os.Remove(target)
			if err := os.Symlink(hdr.Linkname, target); err != nil {
				return err
			}

		case tar.TypeLink:

			linkSrc, ok := links[filepath.Clean(hdr.Linkname)]
			if !ok {
				linkSrc = filepath.Join(destDir, filepath.Clean(hdr.Linkname))
			}
			os.MkdirAll(filepath.Dir(target), 0755)
			if err := os.Link(linkSrc, target); err != nil {
				return err
			}

		case tar.TypeChar, tar.TypeBlock:
			major := uint64(hdr.Devmajor)
			minor := uint64(hdr.Devminor)
			mode := uint32(hdr.Mode)
			if hdr.Typeflag == tar.TypeChar {
				mode |= syscall.S_IFCHR
			} else {
				mode |= syscall.S_IFBLK
			}
			dev := (major << 8) | minor
			syscall.Mknod(target, mode, int(dev))
			os.Lchown(target, hdr.Uid, hdr.Gid)

		case tar.TypeFifo:
			syscall.Mknod(target, syscall.S_IFIFO|uint32(hdr.Mode), 0)
		}
	}
	return nil
}
