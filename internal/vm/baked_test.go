package vm

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBakedImageFor(t *testing.T) {
	for _, img := range bakedImages {
		for _, ref := range []string{img.name, img.name + ":latest"} {
			got, ok := bakedImageFor(ref)
			if !ok || got.name != img.name {
				t.Errorf("bakedImageFor(%q) = %q, %v; want %q", ref, got.name, ok, img.name)
			}
		}
	}
	// exeuntu was sheduntu's name until it grew its own taste. Nothing
	// refers to it any more, and it is an ordinary registry ref now.
	for _, ref := range []string{
		"ubuntu:26.04", "exeuntu", "sheduntu:v1", "notsheduntu", "",
		"debian:13", "debian", "shedian:13",
	} {
		if img, ok := bakedImageFor(ref); ok {
			t.Errorf("bakedImageFor(%q) matched %q, want no match", ref, img.name)
		}
	}
}

// Cache files and digests are attributed to a baked image by its name, so
// the names have to be unambiguous, and every recipe has to render.
func TestBakedImagesAreDistinct(t *testing.T) {
	for i, a := range bakedImages {
		if a.name == "" || a.base == "" || a.version == "" {
			t.Errorf("baked image %d is missing a field: %+v", i, a)
		}
		if strings.Contains(a.script(), terminfoMarker) {
			t.Errorf("%s: terminfo marker left in the rendered recipe", a.name)
		}
		for j, b := range bakedImages {
			if i != j && strings.HasPrefix(b.name, a.name) {
				t.Errorf("baked image name %q is a prefix of %q", a.name, b.name)
			}
		}
	}
}

func TestBakedDigest(t *testing.T) {
	for _, img := range bakedImages {
		got, tag, ok := bakedDigest(img.name + ":abcdefabcdef")
		if !ok || got.name != img.name || tag != "abcdefabcdef" {
			t.Errorf("bakedDigest(%s:abcdefabcdef) = %q, %q, %v", img.name, got.name, tag, ok)
		}
	}
	for _, digest := range []string{"sha256:0123", "sheduntu:", "sheduntu", "ubuntu:26.04", ""} {
		if img, tag, ok := bakedDigest(digest); ok {
			t.Errorf("bakedDigest(%q) = %q, %q; want no match", digest, img.name, tag)
		}
	}
}

func TestPruneOldBakes(t *testing.T) {
	dir := t.TempDir()
	write := func(name string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}

	keep := write("sheduntu-aaaaaaaaaaaa.img")
	keepJSON := write("sheduntu-aaaaaaaaaaaa.img.json")
	stale := write("sheduntu-bbbbbbbbbbbb.img")
	staleJSON := write("sheduntu-bbbbbbbbbbbb.img.json")
	// Referenced by a VM record; superseded, but must survive.
	pinned := write("sheduntu-cccccccccccc.img")
	pinnedJSON := write("sheduntu-cccccccccccc.img.json")
	other := write("ubuntu-26.04.img")
	// Another baked image's files are not sheduntu's to prune, whatever
	// their tag.
	sibling := write("shedian-bbbbbbbbbbbb.img")
	siblingJSON := write("shedian-bbbbbbbbbbbb.img.json")

	pruneOldBakes(dir, sheduntu, map[string]bool{"aaaaaaaaaaaa": true, "cccccccccccc": true})

	for _, path := range []string{keep, keepJSON, pinned, pinnedJSON, other, sibling, siblingJSON} {
		if _, err := os.Stat(path); err != nil {
			t.Errorf("%s should have survived: %v", filepath.Base(path), err)
		}
	}
	for _, path := range []string{stale, staleJSON} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("%s should have been pruned", filepath.Base(path))
		}
	}
}
