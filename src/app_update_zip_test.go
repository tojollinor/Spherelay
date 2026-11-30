package main

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestLocalAppUpdateRequiresReleaseBinary(t *testing.T) {
	const program = "verified executable"
	release := appRelease{Version: "1.2.0", URL: "https://github.com/example", Size: int64(len(program)), Digest: fmt.Sprintf("%x", sha256.Sum256([]byte(program)))}
	for _, tc := range []struct {
		label, entry, content string
		valid                 bool
	}{
		{"matching release", appUpdateBinary(release.Version), program, true},
		{"different bytes", appUpdateBinary(release.Version), "modified executable", false},
		{"non-root entry", "folder/" + appUpdateBinary(release.Version), program, false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			dir := t.TempDir()
			file, err := os.Create(filepath.Join(dir, appUpdateArchive(release.Version)))
			if err != nil {
				t.Fatal(err)
			}
			writer := zip.NewWriter(file)
			entry, err := writer.Create(tc.entry)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := entry.Write([]byte(tc.content)); err != nil {
				t.Fatal(err)
			}
			if err := writer.Close(); err != nil {
				t.Fatal(err)
			}
			if err := file.Close(); err != nil {
				t.Fatal(err)
			}
			var result bytes.Buffer
			err = readLocalAppUpdate(dir, release, &result)
			if tc.valid && (err != nil || result.String() != program) || !tc.valid && err == nil {
				t.Fatalf("archive verification returned %v", err)
			}
		})
	}
}

func TestSignedPackageFromLocalBuilder(t *testing.T) {
	dir := os.Getenv("SPHERELAY_TEST_SIGNED_UPDATE_DIR")
	target := os.Getenv("SPHERELAY_TEST_SIGNED_UPDATE_VERSION")
	if dir == "" || target == "" {
		t.Skip("requires a locally signed package")
	}
	release, err := signedLocalAppRelease(dir, target)
	if err != nil {
		t.Fatal(err)
	}
	if err := readLocalAppUpdate(dir, release, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
}
