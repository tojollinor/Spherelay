package main

import (
	"archive/zip"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

func appUpdateBinary(version string) string {
	return "Spherelay-" + version + "-Windows-x64.exe"
}

func appUpdateArchive(version string) string {
	return "Spherelay-" + version + "-Windows-x64-Update.zip"
}

// Read only the expected file from the archive. Verification uses the digest
// from the release metadata, never a checksum supplied by the archive.
func readLocalAppUpdate(directory string, release appRelease, destination io.Writer) error {
	if release.URL == "" || !appReleaseVersion.MatchString(release.Version) {
		return fmt.Errorf("Keine verifizierte Update-Version verfügbar")
	}
	path := filepath.Join(directory, appUpdateArchive(release.Version))
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > appUpdateMaxSize+(1<<20) {
		return fmt.Errorf("Ungültiges lokales Update-Archiv")
	}
	archive, err := zip.OpenReader(path)
	if err != nil {
		return err
	}
	defer archive.Close()
	if len(archive.File) != 1 {
		return fmt.Errorf("Das Update-Archiv muss genau eine Programmdatei enthalten")
	}
	entry := archive.File[0]
	if entry.Name != appUpdateBinary(release.Version) || !entry.Mode().IsRegular() || entry.UncompressedSize64 != uint64(release.Size) {
		return fmt.Errorf("Programmdatei im Update-Archiv passt nicht zum Release")
	}
	reader, err := entry.Open()
	if err != nil {
		return err
	}
	defer reader.Close()
	return copyVerifiedAppUpdate(destination, reader, release)
}
