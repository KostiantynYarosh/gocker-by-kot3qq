//go:build windows

package setup

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
)

// ProgressFunc is called periodically during a download with bytes downloaded
// and total bytes (-1 if unknown).
type ProgressFunc func(downloaded, total int64)

// Download fetches url and saves it to destPath, calling progress as data arrives.
// If destPath already exists and matches the expected size, the download is skipped.
func Download(url, destPath string, progress ProgressFunc) error {
	if err := os.MkdirAll(filepath.Dir(destPath), 0755); err != nil {
		return err
	}

	resp, err := http.Get(url) //nolint:gosec — URLs are hardcoded constants
	if err != nil {
		return fmt.Errorf("download %s: %w", url, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: HTTP %d", url, resp.StatusCode)
	}

	var total int64 = -1
	if cl := resp.Header.Get("Content-Length"); cl != "" {
		total, _ = strconv.ParseInt(cl, 10, 64)
	}

	// Check if already downloaded (same size).
	if total > 0 {
		if info, err := os.Stat(destPath); err == nil && info.Size() == total {
			if progress != nil {
				progress(total, total)
			}
			return nil // already present
		}
	}

	tmp := destPath + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return fmt.Errorf("download: create %s: %w", tmp, err)
	}
	defer func() {
		f.Close()
		os.Remove(tmp)
	}()

	var downloaded int64
	buf := make([]byte, 32*1024)
	for {
		n, err := resp.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				return werr
			}
			downloaded += int64(n)
			if progress != nil {
				progress(downloaded, total)
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("download: read: %w", err)
		}
	}

	f.Close()
	return os.Rename(tmp, destPath)
}

// humanBytes formats a byte count as a human-readable string.
func humanBytes(b int64) string {
	const (
		KB = 1024
		MB = KB * 1024
	)
	switch {
	case b >= MB:
		return fmt.Sprintf("%.1f MB", float64(b)/MB)
	case b >= KB:
		return fmt.Sprintf("%.1f KB", float64(b)/KB)
	default:
		return fmt.Sprintf("%d B", b)
	}
}
