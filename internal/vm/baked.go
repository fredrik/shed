package vm

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/fredrik/shed/internal/backend"
	"github.com/fredrik/shed/internal/diskfs"
	"github.com/fredrik/shed/internal/vm/vmspec"
	"github.com/fredrik/shed/internal/vsockproto"
)

// A baked image is one shed builds itself instead of pulling: a throwaway
// VM boots an upstream OCI image, runs a recipe, and streams its merged
// rootfs back to become a cached base image. It is baked locally, once.
// The cache key covers only the version and the rendered recipe, so a
// baked image resolves offline — no registry round trip on the create
// path. Upstream updates are picked up by bumping the image's version.
type bakedImage struct {
	// name is the reference users type (also accepted as name:latest), the
	// cache-file prefix (base/<name>-<tag>.img) and the digest scheme
	// recorded in vm.json (<name>:<tag>).
	name string
	// base is the upstream OCI image the recipe runs on.
	base string
	// version forces a rebake when bumped.
	version string
	// script is the recipe as the guest runs it, embedded files spliced
	// in. The cache key hashes this, so a change to an embedded file
	// rebakes too.
	script func() string
}

// bakedImages is every image shed bakes. No name may be a prefix of
// another: cache files and digests are told apart by it.
var bakedImages = []bakedImage{sheduntu, shedian}

// xtermGhosttyTerminfo is spliced into recipes at terminfoMarker. It lives
// in its own file because terminfo source contains backticks, which a Go
// raw string cannot hold.
//
//go:embed xterm-ghostty.ti
var xtermGhosttyTerminfo string

const terminfoMarker = "@@XTERM_GHOSTTY_TERMINFO@@"

func spliceTerminfo(script string) string {
	return strings.Replace(script, terminfoMarker, strings.TrimRight(xtermGhosttyTerminfo, "\n"), 1)
}

// bakedImageFor matches an image reference against the baked images.
func bakedImageFor(ref string) (bakedImage, bool) {
	for _, img := range bakedImages {
		if ref == img.name || ref == img.name+":latest" {
			return img, true
		}
	}
	return bakedImage{}, false
}

// bakedDigest splits a recorded digest of the form <name>:<tag> into the
// baked image it names and the bake tag.
func bakedDigest(digest string) (img bakedImage, tag string, ok bool) {
	for _, img := range bakedImages {
		if tag, ok := strings.CutPrefix(digest, img.name+":"); ok && tag != "" {
			return img, tag, true
		}
	}
	return bakedImage{}, "", false
}

// tag is the cache key of the current recipe.
func (img bakedImage) tag() string {
	sum := sha256.Sum256([]byte(img.version + "\x00" + img.script()))
	return hex.EncodeToString(sum[:])[:12]
}

func (img bakedImage) fileName(tag string) string {
	return img.name + "-" + tag + ".img"
}

// tagOf recovers the bake tag from a cached image path,
// .../<name>-<tag>.img.
func (img bakedImage) tagOf(imgPath string) string {
	return strings.TrimSuffix(strings.TrimPrefix(filepath.Base(imgPath), img.name+"-"), ".img")
}

// ensureImage resolves any image reference, treating baked images
// specially.
func (m *Manager) ensureImage(ctx context.Context, ref string, progress io.Writer) (vmspec.ImageInfo, string, error) {
	if img, ok := bakedImageFor(ref); ok {
		return m.ensureBaked(ctx, img, progress)
	}
	return m.prep.EnsureImage(ctx, ref)
}

func (m *Manager) ensureBaked(ctx context.Context, img bakedImage, progress io.Writer) (vmspec.ImageInfo, string, error) {
	script := img.script()
	tag := img.tag()
	imgPath := filepath.Join(m.cfg.CacheDir, "base", img.fileName(tag))
	infoPath := imgPath + ".json"

	if info, err := loadImageInfo(infoPath); err == nil {
		if _, err := os.Stat(imgPath); err == nil {
			return info, imgPath, nil
		}
	}

	_, basePath, err := m.prep.EnsureImage(ctx, img.base)
	if err != nil {
		return vmspec.ImageInfo{}, "", fmt.Errorf("%s base %s: %w", img.name, img.base, err)
	}

	fmt.Fprintf(progress, "creating the %s base image, please hold (first time only)...\n", img.name)

	bakeDir, err := os.MkdirTemp("", "shed-bake-*")
	if err != nil {
		return vmspec.ImageInfo{}, "", err
	}
	defer os.RemoveAll(bakeDir)
	dataDisk := filepath.Join(bakeDir, "data.img")
	if err := m.prep.EnsureDataDisk(dataDisk, 8); err != nil {
		return vmspec.ImageInfo{}, "", fmt.Errorf("bake data disk: %w", err)
	}

	bctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	serialLog := filepath.Join(m.cfg.CacheDir, img.name+"-bake.log")
	run, err := m.be.Start(bctx, backend.StartRequest{
		Spec: vmspec.Spec{
			Name: img.name + "-bake", Image: img.base,
			CPUs: 2, MemoryMB: 2048, DiskGB: 8,
			Created: time.Now().UTC(),
		},
		BaseDiskPath:  basePath,
		DataDiskPath:  dataDisk,
		KernelPath:    m.kernel,
		SerialLogPath: serialLog,
		GuestConfig: vsockproto.Config{
			Hostname:       img.name,
			AuthorizedKeys: m.guestKeys(),
			BakeScript:     script,
		},
	})
	if err != nil {
		return vmspec.ImageInfo{}, "", fmt.Errorf("bake vm: %w (serial log: %s)", err, serialLog)
	}
	defer run.Kill()

	conn, err := run.DialGuest(bctx, vsockproto.BakeTarPort)
	if err != nil {
		return vmspec.ImageInfo{}, "", fmt.Errorf("fetch baked rootfs: %w", err)
	}
	defer conn.Close()

	fmt.Fprintf(progress, "harvesting baked rootfs into base image...\n")
	if err := diskfs.BuildBaseDisk(conn, imgPath, 16*1024*1024*1024); err != nil {
		return vmspec.ImageInfo{}, "", fmt.Errorf("build %s base: %w", img.name, err)
	}

	info := vmspec.ImageInfo{
		Digest: img.name + ":" + tag,
		Env:    []string{"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"},
		Cmd:    []string{"/bin/bash"},
	}
	if err := saveImageInfo(infoPath, info); err != nil {
		os.Remove(imgPath)
		return vmspec.ImageInfo{}, "", err
	}

	shutdownCtx, cancel2 := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel2()
	run.Shutdown(shutdownCtx)

	keep := m.referencedBakeTags(img)
	keep[tag] = true
	pruneOldBakes(filepath.Dir(imgPath), img, keep)
	return info, imgPath, nil
}

// referencedBakeTags is the set of img's bake tags some VM record still
// points at. Prune must keep these however old they are.
func (m *Manager) referencedBakeTags(img bakedImage) map[string]bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	tags := map[string]bool{}
	for _, e := range m.vms {
		if of, tag, ok := bakedDigest(e.rec.Image.Digest); ok && of.name == img.name {
			tags[tag] = true
		}
	}
	return tags
}

// pruneOldBakes removes superseded base images of img, except those in
// keep: the fresh bake, plus every bake an existing VM is pinned to (VMs
// boot the base they were created on; see basedisk.go). A pinned image is
// released when its last VM is removed and the next bake prunes. Other
// baked images' files are left alone.
func pruneOldBakes(dir string, img bakedImage, keep map[string]bool) {
	matches, _ := filepath.Glob(filepath.Join(dir, img.name+"-*.img"))
	for _, m := range matches {
		if keep[img.tagOf(m)] {
			continue
		}
		os.Remove(m)
		os.Remove(m + ".json")
	}
}

func loadImageInfo(path string) (vmspec.ImageInfo, error) {
	var info vmspec.ImageInfo
	data, err := os.ReadFile(path)
	if err != nil {
		return info, err
	}
	return info, json.Unmarshal(data, &info)
}

func saveImageInfo(path string, info vmspec.ImageInfo) error {
	data, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
