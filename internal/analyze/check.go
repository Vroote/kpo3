package analyze

import (
	"archive/zip"
	"bytes"
	"fmt"
	"path"
	"strings"
)

const (
	maxArchiveEntries = 1000
	maxArchiveBytes   = 100 << 20
)

func checkArtifact(filename string, contents []byte) (bool, []string) {
	if len(contents) == 0 {
		return false, []string{"The artifact is empty."}
	}
	extension := strings.ToLower(path.Ext(filename))
	if extension == ".zip" {
		return checkArchive(contents)
	}
	if isSource(filename) {
		return true, []string{fmt.Sprintf("Found a non-empty source file (%s, %d bytes).", extension, len(contents))}
	}
	return false, []string{"Expected a recognized source file or a ZIP archive."}
}

func checkArchive(contents []byte) (bool, []string) {
	archive, err := zip.NewReader(bytes.NewReader(contents), int64(len(contents)))
	if err != nil {
		return false, []string{"The ZIP directory could not be read."}
	}
	if len(archive.File) > maxArchiveEntries {
		return false, []string{"The ZIP archive contains more than 1000 entries."}
	}

	var declaredSize uint64
	var source, manifest bool
	for _, entry := range archive.File {
		if entry.UncompressedSize64 > maxArchiveBytes-declaredSize {
			return false, []string{"The ZIP archive declares more than 100 MiB of uncompressed data."}
		}
		declaredSize += entry.UncompressedSize64

		if !entry.Mode().IsRegular() {
			continue
		}
		offset, err := entry.DataOffset()
		if err != nil || offset < 0 || offset > int64(len(contents)) ||
			entry.CompressedSize64 > uint64(int64(len(contents))-offset) {
			return false, []string{"The ZIP directory references invalid file data."}
		}
		if entry.UncompressedSize64 == 0 || entry.CompressedSize64 == 0 {
			continue
		}
		if entry.Flags&1 != 0 || (entry.Method != zip.Store && entry.Method != zip.Deflate) {
			continue
		}
		source = source || isSource(entry.Name)
		manifest = manifest || isManifest(entry.Name)
	}

	details := make([]string, 0, 2)
	if source {
		details = append(details, "Found a non-empty source file in the ZIP archive.")
	} else {
		details = append(details, "The ZIP archive lacks a non-empty source file of a recognized type.")
	}
	if manifest {
		details = append(details, "Found a non-empty build manifest in the ZIP archive.")
	} else {
		details = append(details, "The ZIP archive lacks a non-empty build manifest of a recognized type.")
	}
	return source && manifest, details
}

func isSource(filename string) bool {
	switch strings.ToLower(path.Ext(filename)) {
	case ".c", ".cc", ".cpp", ".go", ".java", ".py", ".rs", ".js", ".ts":
		return true
	default:
		return false
	}
}

func isManifest(filename string) bool {
	switch path.Base(filename) {
	case "CMakeLists.txt", "Makefile", "go.mod", "pom.xml", "build.gradle", "pyproject.toml", "Cargo.toml", "package.json":
		return true
	default:
		return false
	}
}
