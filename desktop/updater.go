package desktop

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// ErrChecksumMismatch is returned when a downloaded update binary fails SHA-256 verification.
var ErrChecksumMismatch = errors.New("desktop: update binary SHA-256 checksum mismatch")

// ReleaseManifest describes a latest.json auto-update feed.
type ReleaseManifest struct {
	Version     string                   `json:"version"`
	URL         string                   `json:"url,omitempty"`
	SHA256      string                   `json:"sha256,omitempty"`
	Notes       string                   `json:"notes,omitempty"`
	PublishedAt string                   `json:"published_at,omitempty"`
	Platforms   map[string]PlatformAsset `json:"platforms,omitempty"` // key: "os/arch" e.g. "windows/amd64"
}

// PlatformAsset describes a platform-specific binary download.
type PlatformAsset struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size,omitempty"`
}

// UpdateInfo summarizes the result of an update check.
type UpdateInfo struct {
	CurrentVersion string `json:"current_version"`
	LatestVersion  string `json:"latest_version"`
	Available      bool   `json:"available"`
	URL            string `json:"url,omitempty"`
	SHA256         string `json:"sha256,omitempty"`
	Notes          string `json:"notes,omitempty"`
}

// Updater checks a latest.json manifest and applies verified binary updates.
type Updater struct {
	CurrentVersion string
	ManifestURL    string
	Platform       string // defaults to runtime.GOOS + "/" + runtime.GOARCH
	Client         *http.Client
	MaxBytes       int64 // default 256 MiB
}

func (u *Updater) httpClient() *http.Client {
	if u.Client != nil {
		return u.Client
	}
	return &http.Client{Timeout: 30 * time.Second}
}

func (u *Updater) maxBytes() int64 {
	if u.MaxBytes > 0 {
		return u.MaxBytes
	}
	return 256 << 20
}

func (u *Updater) platformKey() string {
	if u.Platform != "" {
		return u.Platform
	}
	return runtime.GOOS + "/" + runtime.GOARCH
}

// Check fetches the remote latest.json manifest and compares semver versions.
func (u *Updater) Check(ctx context.Context) (*UpdateInfo, error) {
	if strings.TrimSpace(u.ManifestURL) == "" {
		return nil, errors.New("desktop: update manifest URL is empty")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.ManifestURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	res, err := u.httpClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("desktop: update manifest returned %s", res.Status)
	}
	var manifest ReleaseManifest
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&manifest); err != nil {
		return nil, fmt.Errorf("desktop: decode update manifest: %w", err)
	}

	dlURL := manifest.URL
	sum := manifest.SHA256
	if asset, ok := manifest.Platforms[u.platformKey()]; ok {
		if asset.URL != "" {
			dlURL = asset.URL
		}
		if asset.SHA256 != "" {
			sum = asset.SHA256
		}
	}
	info := &UpdateInfo{
		CurrentVersion: u.CurrentVersion,
		LatestVersion:  manifest.Version,
		Available:      CompareSemver(manifest.Version, u.CurrentVersion) > 0 && dlURL != "",
		URL:            dlURL,
		SHA256:         strings.ToLower(strings.TrimSpace(sum)),
		Notes:          manifest.Notes,
	}
	return info, nil
}

// DownloadAndVerify downloads the release binary to destPath and enforces
// strict SHA-256 verification before committing the file.
func (u *Updater) DownloadAndVerify(ctx context.Context, info *UpdateInfo, destPath string) error {
	if info == nil || info.URL == "" {
		return errors.New("desktop: missing update download URL")
	}
	expected := strings.ToLower(strings.TrimSpace(info.SHA256))
	if len(expected) != 64 {
		return errors.New("desktop: update manifest must provide a valid 64-char SHA-256 checksum")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, info.URL, nil)
	if err != nil {
		return err
	}
	res, err := u.httpClient().Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("desktop: download returned %s", res.Status)
	}

	dir := filepath.Dir(destPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".bb-update-*.part")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}

	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, h), io.LimitReader(res.Body, u.maxBytes()+1))
	if err != nil {
		cleanup()
		return err
	}
	if n > u.maxBytes() {
		cleanup()
		return errors.New("desktop: update binary exceeds maximum allowed size")
	}
	actual := hex.EncodeToString(h.Sum(nil))
	if subtle.ConstantTimeCompare([]byte(actual), []byte(expected)) != 1 {
		cleanup()
		return fmt.Errorf("%w: got %s, want %s", ErrChecksumMismatch, actual, expected)
	}
	if err := tmp.Chmod(0o755); err != nil {
		cleanup()
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	if err := os.Rename(tmpName, destPath); err != nil {
		_ = os.Remove(tmpName)
		return err
	}
	return nil
}

// Apply downloads, verifies, and atomically replaces targetBinaryPath.
// On Windows (where a running .exe cannot be overwritten directly), the active
// binary is moved to <target>.old before renaming the verified binary into place.
func (u *Updater) Apply(ctx context.Context, info *UpdateInfo, targetBinaryPath string) error {
	if targetBinaryPath == "" {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		targetBinaryPath = exe
	}
	staged := targetBinaryPath + ".new"
	if err := u.DownloadAndVerify(ctx, info, staged); err != nil {
		return err
	}
	if runtime.GOOS == "windows" {
		oldPath := targetBinaryPath + ".old"
		_ = os.Remove(oldPath)
		if err := os.Rename(targetBinaryPath, oldPath); err != nil {
			_ = os.Remove(staged)
			return err
		}
	}
	if err := os.Rename(staged, targetBinaryPath); err != nil {
		_ = os.Remove(staged)
		return err
	}
	return nil
}

// CompareSemver compares two semantic version strings (with optional leading "v").
// Returns 1 if a > b, -1 if a < b, 0 if equal.
func CompareSemver(a, b string) int {
	pa := parseSemverParts(a)
	pb := parseSemverParts(b)
	for i := 0; i < 3; i++ {
		if pa[i] > pb[i] {
			return 1
		}
		if pa[i] < pb[i] {
			return -1
		}
	}
	return 0
}

func parseSemverParts(v string) [3]int {
	v = strings.TrimSpace(strings.TrimPrefix(v, "v"))
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	var out [3]int
	parts := strings.Split(v, ".")
	for i := 0; i < len(parts) && i < 3; i++ {
		n, _ := strconv.Atoi(parts[i])
		out[i] = n
	}
	return out
}
