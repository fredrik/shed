package vm

import (
	"os"
	"path/filepath"
	"strings"
)

// A VM is pinned to the base disk it was created on: the digest recorded
// in vm.json names a file in the cache, and Start boots that file for as
// long as it exists. Re-resolving the image reference instead would swap
// the lower layer of an overlay whose upper layer was written against the
// old one — apt-upgraded libraries in the data disk shadowing a base whose
// binaries want a newer glibc, say.

// pinnedBaseDisk maps a recorded image digest to its cached base disk:
// sha256:<hex> for a registry image, <name>:<tag> for a baked one. ok is
// false when the digest is unknown or the file is gone.
func pinnedBaseDisk(cacheDir, digest string) (path string, ok bool) {
	var name string
	if hex, isOCI := strings.CutPrefix(digest, "sha256:"); isOCI {
		name = hex + ".img"
	} else if img, tag, isBaked := bakedDigest(digest); isBaked {
		name = img.fileName(tag)
	} else {
		return "", false
	}
	path = filepath.Join(cacheDir, "base", name)
	if _, err := os.Stat(path); err != nil {
		return "", false
	}
	return path, true
}
