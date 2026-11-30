package main

import (
	"archive/zip"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"strings"
)

const localUpdatePublicModulus = "y9x2GzAHcm1utLr4QaGvLFeCpk+lGS2dZ9L0V7d2Z7Lssx0ocTn6OmggCUwG/8CnLCtfCxXQ0FFwCkhEwFoj88d9+jdabImb4g8akh49jbq+CRPaRrjWAcUxWIjCA1DyjT/atUmnuPfeLy9ZPkkYDJSzi6IByXvXxxfe6gLiMdGprKjBBZzPfRwMrxLw0XPbnfl7IGRVl71/04xttVtgb6SOUvjTfVvAgjxk5HN+6od4t/ykZxH7KeXULA07TIIapjh6vQHnaLwj5JChO1G69QiTZp0sVju7luLcD5K9xhTBuN7BG6lGs2CeFdhwHN8ZDaKsF9wCBNGw+A5CxE2yeA5tvqQTua1hRONdoUeryQLaMT/kFG8+oFLK8V3X65zeQHpZFabw9sdFXRxMKnFDPJs1hVnpUfPjEUP+3qQ5Y+5lkeqXh4vFrv9opB2pLqSG/aMlRqavs6hOVmpMmZVpUcCW7hnDGKAvuij2Ig07hQjHd+0AZCZ9qhJswdgWOQAZ"
const localUpdateManifest = "spherelay-update.json"

type signedAppManifest struct {
	Version   string `json:"version"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256"`
	Signature string `json:"signature"`
}

func verifyLocalManifest(m signedAppManifest, target string, key *rsa.PublicKey) (appRelease, error) {
	digest, err := hex.DecodeString(m.SHA256)
	if err != nil || len(digest) != sha256.Size || m.SHA256 != strings.ToLower(m.SHA256) ||
		m.Version != target || !appReleaseVersion.MatchString(target) || m.Size <= 0 || m.Size > appUpdateMaxSize {
		return appRelease{}, fmt.Errorf("Ungültiges Manifest für das lokale Update")
	}
	signature, err := base64.StdEncoding.DecodeString(m.Signature)
	if err != nil {
		return appRelease{}, fmt.Errorf("Ungültige Signatur im lokalen Update")
	}
	hash := sha256.Sum256([]byte(fmt.Sprintf("Spherelay Windows x64 Update v1\n%s\n%d\n%s\n", m.Version, m.Size, m.SHA256)))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, hash[:], signature); err != nil {
		return appRelease{}, fmt.Errorf("Signatur des lokalen Updates konnte nicht bestätigt werden")
	}
	return appRelease{Version: target, Size: m.Size, Digest: m.SHA256}, nil
}

func signedLocalAppRelease(dir, target string) (appRelease, error) {
	archive, err := openLocalAppArchive(dir, target)
	if err != nil {
		return appRelease{}, err
	}
	defer archive.Close()
	for _, entry := range archive.File {
		if entry.Name != localUpdateManifest || !entry.Mode().IsRegular() || entry.UncompressedSize64 > 4096 {
			continue
		}
		reader, err := entry.Open()
		if err != nil {
			return appRelease{}, err
		}
		data, err := io.ReadAll(io.LimitReader(reader, 4097))
		reader.Close()
		var manifest signedAppManifest
		if err != nil || len(data) > 4096 || json.Unmarshal(data, &manifest) != nil {
			return appRelease{}, fmt.Errorf("Lokales Update-Manifest konnte nicht gelesen werden")
		}
		modulus, _ := base64.StdEncoding.DecodeString(localUpdatePublicModulus)
		return verifyLocalManifest(manifest, target, &rsa.PublicKey{N: new(big.Int).SetBytes(modulus), E: 65537})
	}
	return appRelease{}, fmt.Errorf("Das lokale ZIP ist nicht signiert")
}

func latestSignedLocalUpdate(dir string) appRelease {
	if dir == "" {
		return appRelease{}
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return appRelease{}
	}
	best := appRelease{Version: version}
	for _, file := range files {
		target, ok := strings.CutPrefix(file.Name(), "Spherelay-")
		target, suffix := strings.CutSuffix(target, "-Windows-x64-Update.zip")
		if !ok || !suffix || !appReleaseVersion.MatchString(target) || !newerVersion(target, best.Version) {
			continue
		}
		release, err := signedLocalAppRelease(dir, target)
		if err == nil && readLocalAppUpdate(dir, release, io.Discard) == nil {
			best = release
		}
	}
	return best
}

func appUpdateBinary(version string) string {
	return "Spherelay-" + version + "-Windows-x64.exe"
}

func appUpdateArchive(version string) string {
	return "Spherelay-" + version + "-Windows-x64-Update.zip"
}

func openLocalAppArchive(directory, target string) (*zip.ReadCloser, error) {
	if !appReleaseVersion.MatchString(target) {
		return nil, fmt.Errorf("Ungültige Version für das lokale Update")
	}
	path := filepath.Join(directory, appUpdateArchive(target))
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > appUpdateMaxSize+(1<<20) {
		return nil, fmt.Errorf("Ungültiges lokales Update-Archiv")
	}
	return zip.OpenReader(path)
}

// Copy only the expected executable and verify its independently trusted digest.
func readLocalAppUpdate(directory string, release appRelease, destination io.Writer) error {
	archive, err := openLocalAppArchive(directory, release.Version)
	if err != nil {
		return err
	}
	defer archive.Close()
	if len(archive.File) < 1 || len(archive.File) > 2 {
		return fmt.Errorf("Das Update-Archiv muss genau eine Programmdatei enthalten")
	}
	var entry *zip.File
	for _, file := range archive.File {
		if file.Name == appUpdateBinary(release.Version) && entry == nil {
			entry = file
		} else if file.Name != localUpdateManifest || !file.Mode().IsRegular() {
			return fmt.Errorf("Unerwartete Datei im Update-Archiv")
		}
	}
	if entry == nil || !entry.Mode().IsRegular() || entry.UncompressedSize64 != uint64(release.Size) {
		return fmt.Errorf("Programmdatei im Update-Archiv passt nicht zum Release")
	}
	reader, err := entry.Open()
	if err != nil {
		return err
	}
	defer reader.Close()
	return copyVerifiedAppUpdate(destination, reader, release)
}
