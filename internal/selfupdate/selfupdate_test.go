package selfupdate

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRepoSlugDerivesFromRepoURL(t *testing.T) {
	if got := repoSlug(); got != "d3nn7/android-toolbox" {
		t.Fatalf("expected repoSlug to derive owner/repo from buildinfo.RepoURL, got %q", got)
	}
}

func TestAssetForFindsMatchingPlatformArchive(t *testing.T) {
	rel := Release{Assets: []Asset{
		{Name: "android-toolbox_v1.2.3_windows_amd64.zip", URL: "https://example.invalid/win.zip"},
		{Name: "android-toolbox_v1.2.3_linux_amd64.tar.gz", URL: "https://example.invalid/linux.tar.gz"},
		{Name: "android-toolbox_v1.2.3_darwin_arm64.tar.gz", URL: "https://example.invalid/mac-arm.tar.gz"},
		{Name: "SHA256SUMS.txt", URL: "https://example.invalid/sums.txt"},
	}}

	a, err := AssetFor(rel, "windows", "amd64")
	if err != nil || a.Name != "android-toolbox_v1.2.3_windows_amd64.zip" {
		t.Fatalf("expected the windows/amd64 asset, got %+v, err %v", a, err)
	}

	if a.ChecksumsURL != "https://example.invalid/sums.txt" {
		t.Fatalf("expected the release's checksum file to be attached, got %q", a.ChecksumsURL)
	}

	a, err = AssetFor(rel, "darwin", "arm64")
	if err != nil || a.Name != "android-toolbox_v1.2.3_darwin_arm64.tar.gz" {
		t.Fatalf("expected the darwin/arm64 asset, got %+v, err %v", a, err)
	}
}

func TestAssetForErrorsWhenNoPlatformMatches(t *testing.T) {
	rel := Release{Assets: []Asset{{Name: "android-toolbox_v1.2.3_windows_amd64.zip"}}}
	if _, err := AssetFor(rel, "linux", "arm64"); err == nil {
		t.Fatal("expected an error when no asset matches the requested platform")
	}
}

func buildZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for name, content := range files {
		f, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func buildTarGz(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, content := range files {
		hdr := &tar.Header{Name: name, Mode: 0o755, Size: int64(len(content))}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// serveRelease stands in for GitHub: it serves the archive and a
// SHA256SUMS.txt listing it with the given checksum.
func serveRelease(t *testing.T, name string, archive []byte, checksum string) Asset {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/SHA256SUMS.txt" {
			fmt.Fprintf(w, "%s  other-file.zip\n%s  %s\n", strings.Repeat("0", 64), checksum, name)
			return
		}
		w.Write(archive)
	}))
	t.Cleanup(server.Close)
	return Asset{Name: name, URL: server.URL + "/" + name, ChecksumsURL: server.URL + "/SHA256SUMS.txt"}
}

// TestApplyReplacesTheBinaryAndKeepsTheOldOneAside is the core end-to-end
// check for the self-update mechanics: Asset.URL is entirely
// caller-supplied, so a real httptest.Server can stand in for GitHub's
// asset download without touching the network - this exercises the actual
// download/extract/rename-swap sequence, not just its individual pieces.
func TestApplyReplacesTheBinaryAndKeepsTheOldOneAside(t *testing.T) {
	archive := buildZip(t, map[string]string{"android-toolbox.exe": "new binary content"})
	asset := serveRelease(t, "android-toolbox_v1.0.0_windows_amd64.zip", archive, sha256Hex(archive))

	dir := t.TempDir()
	exePath := filepath.Join(dir, "android-toolbox.exe")
	if err := os.WriteFile(exePath, []byte("old binary content"), 0o755); err != nil {
		t.Fatal(err)
	}

	var progressMsgs []string
	err := Apply(context.Background(), asset, exePath, "windows", func(msg string) { progressMsgs = append(progressMsgs, msg) })
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}

	got, err := os.ReadFile(exePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "new binary content" {
		t.Fatalf("expected the binary to be replaced, got %q", got)
	}

	oldContent, err := os.ReadFile(exePath + ".old")
	if err != nil {
		t.Fatalf("expected the original binary to be kept aside as .old: %v", err)
	}
	if string(oldContent) != "old binary content" {
		t.Fatalf("expected .old to hold the original content, got %q", oldContent)
	}

	if len(progressMsgs) == 0 {
		t.Fatal("expected at least one progress message")
	}

	CleanupOldBinary(exePath)
	if _, err := os.Stat(exePath + ".old"); !os.IsNotExist(err) {
		t.Fatal("expected CleanupOldBinary to remove the .old file")
	}
}

// TestApplyExtractsFromTarGzOnUnixPlatforms proves the non-Windows archive
// format (.tar.gz, no file extension on the binary) is handled too.
func TestApplyExtractsFromTarGzOnUnixPlatforms(t *testing.T) {
	archive := buildTarGz(t, map[string]string{"android-toolbox": "unix binary content"})
	asset := serveRelease(t, "android-toolbox_v1.0.0_linux_amd64.tar.gz", archive, sha256Hex(archive))

	dir := t.TempDir()
	exePath := filepath.Join(dir, "android-toolbox")
	if err := os.WriteFile(exePath, []byte("old"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := Apply(context.Background(), asset, exePath, "linux", nil); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	got, err := os.ReadFile(exePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "unix binary content" {
		t.Fatalf("expected the binary to be replaced, got %q", got)
	}
}

// TestApplyFailsCleanlyWhenBinaryMissingFromArchive proves a malformed or
// unexpected release asset produces a clear error rather than silently
// leaving the current binary renamed aside with nothing to replace it.
func TestApplyFailsCleanlyWhenBinaryMissingFromArchive(t *testing.T) {
	archive := buildZip(t, map[string]string{"readme.txt": "oops, wrong file"})
	asset := serveRelease(t, "android-toolbox_v1.0.0_windows_amd64.zip", archive, sha256Hex(archive))

	dir := t.TempDir()
	exePath := filepath.Join(dir, "android-toolbox.exe")
	if err := os.WriteFile(exePath, []byte("old binary content"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := Apply(context.Background(), asset, exePath, "windows", nil); err == nil {
		t.Fatal("expected an error when the archive doesn't contain the expected binary")
	}

	// The original binary must be untouched - extraction failed before any
	// renaming happened.
	got, err := os.ReadFile(exePath)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "old binary content" {
		t.Fatal("expected the original binary to be left in place after a failed extraction")
	}
	if _, err := os.Stat(exePath + ".old"); !os.IsNotExist(err) {
		t.Fatal("expected no .old file to be created when extraction never got that far")
	}
}

// TestApplyRefusesUnverifiedArchives proves a wrong or missing checksum
// stops the update before the current binary is touched.
func TestApplyRefusesUnverifiedArchives(t *testing.T) {
	const name = "android-toolbox_v1.0.0_linux_amd64.tar.gz"
	archive := buildTarGz(t, map[string]string{"android-toolbox": "tampered"})

	mismatch := serveRelease(t, name, archive, strings.Repeat("a", 64))
	noFile := serveRelease(t, name, archive, sha256Hex(archive))
	noFile.ChecksumsURL = ""
	unreachable := serveRelease(t, name, archive, sha256Hex(archive))
	unreachable.ChecksumsURL = "http://127.0.0.1:0/SHA256SUMS.txt"
	notListed := serveRelease(t, "something-else.tar.gz", archive, sha256Hex(archive))
	notListed.Name = name

	for label, asset := range map[string]Asset{
		"mismatch":         mismatch,
		"no sums file":     noFile,
		"unreachable":      unreachable,
		"entry not listed": notListed,
	} {
		t.Run(label, func(t *testing.T) {
			exePath := filepath.Join(t.TempDir(), "android-toolbox")
			if err := os.WriteFile(exePath, []byte("old"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := Apply(context.Background(), asset, exePath, "linux", nil); err == nil {
				t.Fatal("expected Apply to refuse an unverified archive")
			}
			got, err := os.ReadFile(exePath)
			if err != nil || string(got) != "old" {
				t.Fatalf("expected the current binary to stay untouched, got %q, err %v", got, err)
			}
		})
	}
}
