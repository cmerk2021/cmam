// Package installer implements the download → verify → extract → install
// pipeline, including checksum verification, safe tar extraction, atomic
// replacement with rollback, and uninstall.
package installer

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/cmerk2021/cmam/internal/github"
)

// ParseChecksums parses standard `sha256sum` output ("<hash>  <filename>")
// into a filename → hex-hash map.
func ParseChecksums(r io.Reader) (map[string]string, error) {
	sums := map[string]string{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			return nil, fmt.Errorf("malformed checksums line: %q", line)
		}
		hash := strings.ToLower(fields[0])
		if len(hash) != 64 {
			return nil, fmt.Errorf("invalid sha256 hash in checksums: %q", fields[0])
		}
		// sha256sum may prefix binary-mode filenames with '*'.
		name := strings.TrimPrefix(fields[1], "*")
		sums[name] = hash
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("reading checksums: %w", err)
	}
	return sums, nil
}

// FileSHA256 computes the hex SHA-256 of a file.
func FileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// VerifyChecksum checks that the file at path matches the entry for
// assetName in the checksums map. A missing entry is an error: verification
// is never skipped. On mismatch the file is deleted.
func VerifyChecksum(path, assetName string, sums map[string]string) (string, error) {
	want, ok := sums[assetName]
	if !ok {
		return "", fmt.Errorf("checksums.txt has no entry for %s; refusing to install unverified binary", assetName)
	}
	got, err := FileSHA256(path)
	if err != nil {
		return "", fmt.Errorf("hashing %s: %w", path, err)
	}
	if got != want {
		os.Remove(path)
		return "", fmt.Errorf("checksum mismatch for %s: expected %s, got %s (file deleted)", assetName, want, got)
	}
	return got, nil
}

// VerifyRelease verifies archivePath against the release's checksums.txt,
// downloading it to sumsPath. If the release has no checksums.txt (404), it
// falls back to the SHA-256 GitHub computed for the asset. If neither is
// available the archive is deleted and an error is returned, so nothing
// unverified is ever installed. It returns the verified hex SHA-256.
func VerifyRelease(ctx context.Context, gh *github.Client, repo, tag, asset, archivePath, sumsPath string) (string, error) {
	err := gh.Download(ctx, github.DownloadURL(repo, tag, "checksums.txt"), sumsPath, nil)
	switch {
	case err == nil:
		f, err := os.Open(sumsPath)
		if err != nil {
			return "", err
		}
		sums, err := ParseChecksums(f)
		f.Close()
		if err != nil {
			return "", err
		}
		return VerifyChecksum(archivePath, asset, sums)
	case errors.Is(err, github.ErrAssetNotFound):
		want, derr := gh.AssetDigest(ctx, repo, tag, asset)
		if derr != nil {
			os.Remove(archivePath)
			return "", fmt.Errorf("release has no checksums.txt and no GitHub digest is available (%v); refusing to install unverified binary", derr)
		}
		return VerifyChecksum(archivePath, asset, map[string]string{asset: want})
	default:
		return "", err
	}
}
