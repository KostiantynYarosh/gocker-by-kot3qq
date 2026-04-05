//go:build linux

package agent

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/wingocker/wingocker/internal/idgen"
)

// ─── Dockerfile parser ────────────────────────────────────────────────────────

type dfInstruction struct {
	Cmd  string // uppercase: FROM, RUN, COPY, ADD, ENV, …
	Args string
}

// parseDockerfile parses a Dockerfile into a list of instructions.
// It handles line continuations (\), comments (#), and blank lines.
func parseDockerfile(content string) ([]dfInstruction, error) {
	var result []dfInstruction
	lines := strings.Split(strings.ReplaceAll(content, "\r\n", "\n"), "\n")

	var cur strings.Builder
	for _, line := range lines {
		// If we're not in a continuation, strip leading whitespace for directive detection.
		trimmed := strings.TrimSpace(line)

		// Skip blank lines and comments when not continuing.
		if cur.Len() == 0 {
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
		}

		// Line continuation.
		if strings.HasSuffix(strings.TrimRight(line, " \t"), "\\") {
			cur.WriteString(strings.TrimRight(line, " \t\\"))
			cur.WriteString(" ")
			continue
		}

		cur.WriteString(line)
		full := strings.TrimSpace(cur.String())
		cur.Reset()

		if full == "" || strings.HasPrefix(full, "#") {
			continue
		}

		parts := strings.SplitN(full, " ", 2)
		cmd := strings.ToUpper(strings.TrimSpace(parts[0]))
		args := ""
		if len(parts) > 1 {
			args = strings.TrimSpace(parts[1])
		}
		result = append(result, dfInstruction{Cmd: cmd, Args: args})
	}
	return result, nil
}

// parseJSONOrShell interprets args as either a JSON array (exec form) or a
// shell command string. Returns the command tokens and true if exec form.
func parseJSONOrShell(args string) ([]string, bool) {
	args = strings.TrimSpace(args)
	if strings.HasPrefix(args, "[") {
		var tokens []string
		if err := json.Unmarshal([]byte(args), &tokens); err == nil {
			return tokens, true
		}
	}
	return []string{"sh", "-c", args}, false
}

// parseEnvArgs handles both old-style `ENV KEY VALUE` and new-style `ENV K=V K2=V2`.
func parseEnvArgs(args string) []string {
	args = strings.TrimSpace(args)
	if strings.Contains(args, "=") {
		return splitQuotedFields(args)
	}
	// Old style: ENV KEY VALUE
	parts := strings.SplitN(args, " ", 2)
	if len(parts) == 2 {
		return []string{parts[0] + "=" + strings.TrimSpace(parts[1])}
	}
	return []string{args}
}

// splitQuotedFields splits on whitespace, respecting single and double quotes.
func splitQuotedFields(s string) []string {
	var result []string
	var cur strings.Builder
	inQuote := false
	var quoteChar byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inQuote {
			if c == quoteChar {
				inQuote = false
			} else {
				cur.WriteByte(c)
			}
		} else {
			switch c {
			case '"', '\'':
				inQuote = true
				quoteChar = c
			case ' ', '\t':
				if cur.Len() > 0 {
					result = append(result, cur.String())
					cur.Reset()
				}
			default:
				cur.WriteByte(c)
			}
		}
	}
	if cur.Len() > 0 {
		result = append(result, cur.String())
	}
	return result
}

// parseFrom extracts the image ref and optional alias from a FROM instruction.
// e.g. "ubuntu:22.04 AS builder" → ("ubuntu:22.04", "builder")
func parseFrom(args string) (ref, alias string) {
	upper := strings.ToUpper(args)
	if idx := strings.Index(upper, " AS "); idx >= 0 {
		return strings.TrimSpace(args[:idx]), strings.TrimSpace(args[idx+4:])
	}
	return strings.TrimSpace(args), ""
}

// substituteArgs replaces ${VAR} and $VAR references in s with values from args.
func substituteArgs(s string, args map[string]string) string {
	for k, v := range args {
		s = strings.ReplaceAll(s, "${"+k+"}", v)
		s = strings.ReplaceAll(s, "$"+k, v)
	}
	return s
}

// ─── Builder ──────────────────────────────────────────────────────────────────

// Builder executes a parsed Dockerfile step-by-step and produces a LocalImage.
type Builder struct {
	runner *Runner
	images *ImageManager
	out    io.Writer // streaming build log
}

// NewBuilder creates a Builder that writes progress to out.
func NewBuilder(runner *Runner, images *ImageManager, out io.Writer) *Builder {
	return &Builder{runner: runner, images: images, out: out}
}

func (b *Builder) logf(format string, args ...interface{}) {
	fmt.Fprintf(b.out, format, args...)
}

// Build parses dockerfileContent, runs every instruction against contextDir,
// registers the resulting LocalImage, and returns it.
func (b *Builder) Build(ctx context.Context, dockerfileContent, contextDir string, tags []string) (*LocalImage, error) {
	instructions, err := parseDockerfile(dockerfileContent)
	if err != nil {
		return nil, fmt.Errorf("build: parse Dockerfile: %w", err)
	}
	if len(instructions) == 0 {
		return nil, fmt.Errorf("build: Dockerfile is empty")
	}

	// Current build state.
	var currentLayers []string // ordered base→top
	var currentCfg ImageConfig
	argValues := make(map[string]string)

	total := len(instructions)

	for step, instr := range instructions {
		b.logf("Step %d/%d : %s %s\n", step+1, total, instr.Cmd, instr.Args)

		switch instr.Cmd {

		case "FROM":
			ref, _ := parseFrom(instr.Args)
			ref = substituteArgs(ref, argValues)
			if ref == "scratch" {
				currentLayers = nil
				currentCfg = ImageConfig{}
				b.logf(" ---> FROM scratch\n")
				continue
			}
			if _, err := b.images.Get(ref); err != nil {
				b.logf(" ---> Pulling %s\n", ref)
				if _, err := b.images.Pull(ctx, ref, "", ""); err != nil {
					return nil, fmt.Errorf("build: FROM %s: %w", ref, err)
				}
			}
			base, err := b.images.Get(ref)
			if err != nil {
				return nil, fmt.Errorf("build: FROM %s: %w", ref, err)
			}
			currentLayers = append([]string{}, base.LayerDirs...)
			currentCfg = base.Config
			b.logf(" ---> %s\n", base.ShortID)

		case "ARG":
			if strings.Contains(instr.Args, "=") {
				parts := strings.SplitN(instr.Args, "=", 2)
				key := strings.TrimSpace(parts[0])
				val := strings.TrimSpace(parts[1])
				if _, exists := argValues[key]; !exists {
					argValues[key] = val
				}
			}
			// ARG with no default is a no-op unless supplied at build time.

		case "RUN":
			cmd, _ := parseJSONOrShell(instr.Args)
			layerDir, err := b.runStep(ctx, currentLayers, currentCfg, cmd)
			if err != nil {
				return nil, fmt.Errorf("build step %d (%s): %w", step+1, instr.Cmd, err)
			}
			currentLayers = append(currentLayers, layerDir)

		case "COPY", "ADD":
			layerDir, err := b.copyStep(instr.Cmd, instr.Args, contextDir)
			if err != nil {
				return nil, fmt.Errorf("build step %d (%s): %w", step+1, instr.Cmd, err)
			}
			currentLayers = append(currentLayers, layerDir)

		case "WORKDIR":
			dir := instr.Args
			if !strings.HasPrefix(dir, "/") && currentCfg.WorkingDir != "" {
				dir = currentCfg.WorkingDir + "/" + dir
			}
			if dir == "" {
				dir = "/"
			}
			currentCfg.WorkingDir = dir
			b.logf(" ---> WORKDIR %s\n", dir)

		case "ENV":
			pairs := parseEnvArgs(instr.Args)
			currentCfg.Env = mergeEnvs(currentCfg.Env, pairs)
			b.logf(" ---> ENV %s\n", strings.Join(pairs, " "))

		case "CMD":
			cmd, isExec := parseJSONOrShell(instr.Args)
			currentCfg.Cmd = cmd
			_ = isExec
			b.logf(" ---> CMD %s\n", instr.Args)

		case "ENTRYPOINT":
			ep, _ := parseJSONOrShell(instr.Args)
			currentCfg.Entrypoint = ep
			b.logf(" ---> ENTRYPOINT %s\n", instr.Args)

		case "USER":
			currentCfg.User = instr.Args
			b.logf(" ---> USER %s\n", instr.Args)

		case "LABEL":
			if currentCfg.Labels == nil {
				currentCfg.Labels = make(map[string]string)
			}
			for _, pair := range splitQuotedFields(instr.Args) {
				kv := strings.SplitN(pair, "=", 2)
				if len(kv) == 2 {
					currentCfg.Labels[strings.Trim(kv[0], "\"")] = strings.Trim(kv[1], "\"")
				}
			}
			b.logf(" ---> LABEL %s\n", instr.Args)

		case "EXPOSE":
			// Informational only — record in labels.
			if currentCfg.Labels == nil {
				currentCfg.Labels = make(map[string]string)
			}
			currentCfg.Labels["expose."+instr.Args] = "true"
			b.logf(" ---> EXPOSE %s\n", instr.Args)

		case "VOLUME":
			b.logf(" ---> VOLUME %s (declaration only)\n", instr.Args)

		case "ONBUILD", "STOPSIGNAL", "HEALTHCHECK", "SHELL":
			b.logf(" ---> %s (not implemented, skipping)\n", instr.Cmd)

		default:
			return nil, fmt.Errorf("build: unknown Dockerfile instruction %q", instr.Cmd)
		}
	}

	// Compute a unique image ID from config + layers + timestamp.
	imageID, err := b.computeImageID(currentCfg, currentLayers)
	if err != nil {
		return nil, fmt.Errorf("build: compute image ID: %w", err)
	}

	var totalSize int64
	for _, d := range currentLayers {
		totalSize += dirSize(d)
	}

	img := &LocalImage{
		ID:           imageID,
		ShortID:      imageID[:12],
		RepoTags:     tags,
		LayerDirs:    currentLayers,
		Config:       currentCfg,
		OS:           "linux",
		Architecture: "amd64",
		Size:         totalSize,
		CreatedAt:    time.Now(),
	}

	if err := b.images.saveMetadata(img); err != nil {
		return nil, fmt.Errorf("build: save metadata: %w", err)
	}
	b.images.mu.Lock()
	b.images.images[imageID] = img
	b.images.mu.Unlock()

	b.logf("Successfully built %s\n", imageID[:12])
	for _, tag := range tags {
		b.logf("Successfully tagged %s\n", tag)
	}
	return img, nil
}

// ─── RUN instruction ─────────────────────────────────────────────────────────

// runStep creates a throw-away container from the current layers, executes cmd
// inside it, commits the writable upper layer, then destroys the container.
func (b *Builder) runStep(ctx context.Context, layers []string, cfg ImageConfig, cmd []string) (string, error) {
	tempID := "build-" + idgen.NewID()[:20]
	b.logf(" ---> Running in %s\n", tempID[:16])

	workDir := cfg.WorkingDir
	if workDir == "" {
		workDir = "/"
	}

	if err := b.createBuildContainer(tempID, cmd, cfg.Env, workDir, cfg.User, layers); err != nil {
		return "", fmt.Errorf("create build container: %w", err)
	}

	if err := b.runner.Start(ctx, tempID); err != nil {
		b.runner.Remove(ctx, tempID) //nolint
		return "", fmt.Errorf("start build container: %w", err)
	}

	// Wait for the process to finish.
	exitCode, err := b.runner.Wait(ctx, tempID)
	if err != nil {
		b.runner.Remove(ctx, tempID) //nolint
		return "", fmt.Errorf("wait build container: %w", err)
	}

	// Stream captured output to the build log.
	if rc, lerr := b.runner.Logs(tempID); lerr == nil {
		io.Copy(b.out, rc) //nolint
		rc.Close()
	}

	if exitCode != 0 {
		b.runner.Remove(ctx, tempID) //nolint
		return "", fmt.Errorf("command returned non-zero exit code %d", exitCode)
	}

	// Commit the container's writable layer before removing it.
	rec, err := b.runner.State(tempID)
	if err != nil {
		b.runner.Remove(ctx, tempID) //nolint
		return "", err
	}
	layerDir, err := b.commitUpper(rec.Overlay.UpperDir)
	if err != nil {
		b.runner.Remove(ctx, tempID) //nolint
		return "", fmt.Errorf("commit layer: %w", err)
	}

	b.runner.Remove(ctx, tempID) //nolint
	b.logf(" ---> %s\n", filepath.Base(layerDir)[:12])
	return layerDir, nil
}

// createBuildContainer manually wires up the OCI bundle and overlayfs for a
// build step without going through ImageManager (we already have layer dirs).
func (b *Builder) createBuildContainer(id string, cmd, env []string, workDir, user string, lowerDirs []string) error {
	containerDir := filepath.Join(b.runner.dataDir, "containers", id)
	bundleDir := filepath.Join(containerDir, "bundle")
	overlayDir := filepath.Join(containerDir, "overlay")

	for _, d := range []string{bundleDir, overlayDir} {
		if err := os.MkdirAll(d, 0755); err != nil {
			return err
		}
	}

	var overlay *OverlayMount
	var err error

	if len(lowerDirs) > 0 {
		overlay, err = PrepareOverlay(overlayDir, id, lowerDirs)
		if err != nil {
			return fmt.Errorf("overlay: %w", err)
		}
	} else {
		// FROM scratch: empty root filesystem.
		merged := filepath.Join(overlayDir, "merged")
		upper := filepath.Join(overlayDir, "upper")
		work := filepath.Join(overlayDir, "work")
		for _, d := range []string{merged, upper, work} {
			if err := os.MkdirAll(d, 0755); err != nil {
				return err
			}
		}
		overlay = &OverlayMount{
			ContainerID: id,
			MergedDir:   merged,
			UpperDir:    upper,
			WorkDir:     work,
		}
	}

	if len(cmd) == 0 {
		cmd = []string{"/bin/sh"}
	}

	spec := buildSpec(id, overlay.MergedDir, cmd, env, workDir, user, false, nil, 0, 0, id[:12], "")
	specJSON, err := json.MarshalIndent(spec, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(bundleDir, "config.json"), specJSON, 0644); err != nil {
		return err
	}

	rec := &ContainerRecord{
		ID:         id,
		BundleDir:  bundleDir,
		OverlayDir: overlayDir,
		Overlay:    overlay,
		Status:     "created",
		waitCh:     make(chan struct{}),
	}

	b.runner.mu.Lock()
	b.runner.containers[id] = rec
	b.runner.mu.Unlock()
	return nil
}

// commitUpper copies the contents of the overlay upper directory into a new
// layer directory under images/layers/ and returns the layer directory path.
func (b *Builder) commitUpper(upperDir string) (string, error) {
	// Use a random ID — content-addressability is a nice-to-have, not required.
	layerID := idgen.NewID()
	layerDir := filepath.Join(b.runner.dataDir, "images", "layers", layerID)

	if err := os.MkdirAll(layerDir, 0755); err != nil {
		return "", err
	}

	if err := copyDir(upperDir, layerDir); err != nil {
		os.RemoveAll(layerDir)
		return "", err
	}
	return layerDir, nil
}

// ─── COPY / ADD instruction ───────────────────────────────────────────────────

// copyStep handles COPY and ADD. It creates a new layer directory and copies
// (or extracts) sources from contextDir into it.
func (b *Builder) copyStep(instrCmd, args, contextDir string) (string, error) {
	parts := strings.Fields(args)

	// Strip option flags (e.g. --chown=..., --from=...).
	i := 0
	for i < len(parts) && strings.HasPrefix(parts[i], "--") {
		i++
	}
	parts = parts[i:]

	if len(parts) < 2 {
		return "", fmt.Errorf("%s: need at least one source and a destination", instrCmd)
	}

	srcs := parts[:len(parts)-1]
	dst := parts[len(parts)-1]

	layerID := idgen.NewID()
	layerDir := filepath.Join(b.runner.dataDir, "images", "layers", layerID)
	if err := os.MkdirAll(layerDir, 0755); err != nil {
		return "", err
	}

	// Resolve destination inside the layer.
	layerDst := filepath.Join(layerDir, filepath.FromSlash(dst))
	dstIsDir := strings.HasSuffix(dst, "/") || len(srcs) > 1
	if dstIsDir {
		if err := os.MkdirAll(layerDst, 0755); err != nil {
			os.RemoveAll(layerDir)
			return "", err
		}
	} else {
		if err := os.MkdirAll(filepath.Dir(layerDst), 0755); err != nil {
			os.RemoveAll(layerDir)
			return "", err
		}
	}

	for _, src := range srcs {
		srcPath := filepath.Join(contextDir, filepath.FromSlash(src))

		// ADD: auto-extract recognised archives.
		if instrCmd == "ADD" && isTarFile(srcPath) {
			f, err := os.Open(srcPath)
			if err != nil {
				os.RemoveAll(layerDir)
				return "", fmt.Errorf("ADD: open %s: %w", src, err)
			}
			err = extractTar(f, layerDst)
			f.Close()
			if err != nil {
				os.RemoveAll(layerDir)
				return "", fmt.Errorf("ADD: extract %s: %w", src, err)
			}
			continue
		}

		info, err := os.Lstat(srcPath)
		if err != nil {
			os.RemoveAll(layerDir)
			return "", fmt.Errorf("%s: source %q: %w", instrCmd, src, err)
		}

		if info.IsDir() {
			if err := copyDir(srcPath, layerDst); err != nil {
				os.RemoveAll(layerDir)
				return "", err
			}
		} else {
			var dstFile string
			if dstIsDir {
				dstFile = filepath.Join(layerDst, filepath.Base(src))
			} else {
				dstFile = layerDst
			}
			if err := copyFile(srcPath, dstFile, info.Mode()); err != nil {
				os.RemoveAll(layerDir)
				return "", err
			}
		}
	}

	b.logf(" ---> %s %s\n", instrCmd, args)
	return layerDir, nil
}

// ─── Helpers ──────────────────────────────────────────────────────────────────

// computeImageID hashes the final config + layer list + current nanosecond so
// every build produces a unique ID even with identical inputs.
func (b *Builder) computeImageID(cfg ImageConfig, layers []string) (string, error) {
	payload := struct {
		Config ImageConfig
		Layers []string
		TS     string
	}{cfg, layers, strconv.FormatInt(time.Now().UnixNano(), 10)}

	data, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// copyDir recursively copies a directory tree from src to dst.
func copyDir(src, dst string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, info.Mode())
		}
		return copyFile(path, target, info.Mode())
	})
}

func copyFile(src, dst string, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	defer out.Close()
	_, err = io.Copy(out, in)
	return err
}

func isTarFile(path string) bool {
	lower := strings.ToLower(path)
	return strings.HasSuffix(lower, ".tar") ||
		strings.HasSuffix(lower, ".tar.gz") ||
		strings.HasSuffix(lower, ".tgz") ||
		strings.HasSuffix(lower, ".tar.bz2") ||
		strings.HasSuffix(lower, ".tar.xz")
}

func dirSize(path string) int64 {
	var total int64
	filepath.Walk(path, func(_ string, info os.FileInfo, err error) error { //nolint
		if err == nil && !info.IsDir() {
			total += info.Size()
		}
		return nil
	})
	return total
}

// tarDir writes a directory tree to a tar.Writer (used for hashing).
func tarDir(srcDir string, tw *tar.Writer) error {
	return filepath.Walk(srcDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		hdr, err := tar.FileInfoHeader(info, "")
		if err != nil {
			return err
		}
		hdr.Name = rel
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.Copy(tw, f)
		return err
	})
}

// ensure tarDir is referenced (used if we add content-hash layer IDs later).
var _ = tarDir
