package updates

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	serviceName     = "aura"
	checksumsName   = "checksums.txt"
	maxArchiveBytes = 200 << 20
	maxBinaryBytes  = 500 << 20
	restartDelay    = "--on-active=3"
)

var (
	ErrNoUpdate   = errors.New("no update is available")
	ErrInstalling = errors.New("an update is already in progress")
)

var downloadClient = &http.Client{Timeout: 5 * time.Minute}

func Install(ctx context.Context) (string, error) {
	if !installing.CompareAndSwap(false, true) {
		return "", ErrInstalling
	}
	release, err := install(ctx)
	if err != nil {
		installing.Store(false)
		return "", err
	}
	return release.Version, nil
}

func install(ctx context.Context) (Release, error) {
	release, ok := Latest()
	if !ok || !newer(release.Version, current) {
		return Release{}, ErrNoUpdate
	}

	assetName, err := archiveName()
	if err != nil {
		return Release{}, err
	}
	archiveURL := assetURL(release, assetName)
	if archiveURL == "" {
		return Release{}, fmt.Errorf("release %s has no %s asset", release.Tag, assetName)
	}
	checksumsURL := assetURL(release, checksumsName)
	if checksumsURL == "" {
		return Release{}, fmt.Errorf("release %s has no %s asset", release.Tag, checksumsName)
	}

	if _, err := exec.LookPath("systemd-run"); err != nil {
		return Release{}, fmt.Errorf("systemd-run is required to restart Aura")
	}

	archive, err := download(ctx, archiveURL, maxArchiveBytes)
	if err != nil {
		return Release{}, fmt.Errorf("download %s: %w", assetName, err)
	}
	checksums, err := download(ctx, checksumsURL, 1<<20)
	if err != nil {
		return Release{}, fmt.Errorf("download %s: %w", checksumsName, err)
	}
	if err := verify(archive, checksums, assetName); err != nil {
		return Release{}, err
	}

	binary, err := extract(archive)
	if err != nil {
		return Release{}, err
	}

	if err := replace(binary); err != nil {
		return Release{}, err
	}

	out, err := exec.Command("systemd-run", restartDelay, "--collect", "systemctl", "restart", serviceName).CombinedOutput()
	if err != nil {
		return Release{}, fmt.Errorf("schedule restart: %v: %s", err, strings.TrimSpace(string(out)))
	}
	return release, nil
}

func archiveName() (string, error) {
	switch runtime.GOARCH {
	case "amd64":
		return "aura_linux_x86_64.tar.gz", nil
	case "arm64":
		return "aura_linux_arm64.tar.gz", nil
	}
	return "", fmt.Errorf("unsupported architecture: %s", runtime.GOARCH)
}

func assetURL(r Release, name string) string {
	for _, a := range r.Assets {
		if a.Name == name {
			return a.URL
		}
	}
	return ""
}

func download(ctx context.Context, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Aura")
	resp, err := downloadClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("server returned %s", resp.Status)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("file is larger than expected")
	}
	return data, nil
}

func verify(archive, checksums []byte, name string) error {
	sum := sha256.Sum256(archive)
	actual := hex.EncodeToString(sum[:])
	scanner := bufio.NewScanner(bytes.NewReader(checksums))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) != 2 || strings.TrimPrefix(fields[1], "*") != name {
			continue
		}
		if !strings.EqualFold(fields[0], actual) {
			return fmt.Errorf("checksum mismatch for %s", name)
		}
		return nil
	}
	return fmt.Errorf("no checksum found for %s", name)
}

func extract(archive []byte) ([]byte, error) {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return nil, fmt.Errorf("open archive: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read archive: %w", err)
		}
		if header.Typeflag != tar.TypeReg || filepath.Base(header.Name) != "aura" {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(tr, maxBinaryBytes+1))
		if err != nil {
			return nil, fmt.Errorf("read binary: %w", err)
		}
		if int64(len(data)) > maxBinaryBytes {
			return nil, fmt.Errorf("binary is larger than expected")
		}
		return data, nil
	}
	return nil, fmt.Errorf("the archive does not contain the aura binary")
}

func replace(binary []byte) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate executable: %w", err)
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return fmt.Errorf("locate executable: %w", err)
	}
	tmp := exe + ".new"
	if err := os.WriteFile(tmp, binary, 0o755); err != nil {
		return fmt.Errorf("write new binary: %w", err)
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("chmod new binary: %w", err)
	}
	if err := os.Rename(tmp, exe); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("replace binary: %w", err)
	}
	return nil
}
