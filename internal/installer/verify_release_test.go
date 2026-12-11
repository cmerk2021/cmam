package installer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/cmerk2021/cmam/internal/github"
)

func TestVerifyReleaseDigestFallback(t *testing.T) {
	data := []byte("archive-bytes")
	sum := sha256.Sum256(data)
	good := hex.EncodeToString(sum[:])
	const asset = "app_1.0.0_linux_amd64.tar.gz"

	run := func(t *testing.T, digest string) (string, string, error) {
		mux := http.NewServeMux() // no checksums.txt -> 404
		mux.HandleFunc("/repos/o/app/releases/tags/v1.0.0", func(w http.ResponseWriter, r *http.Request) {
			d := ""
			if digest != "" {
				d = fmt.Sprintf(`,"digest":%q`, digest)
			}
			fmt.Fprintf(w, `{"assets":[{"name":%q%s}]}`, asset, d)
		})
		srv := httptest.NewServer(mux)
		defer srv.Close()
		gh := &github.Client{BaseURL: srv.URL, APIBaseURL: srv.URL, HTTP: rewriteClient(srv)}
		dir := t.TempDir()
		p := filepath.Join(dir, asset)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := VerifyRelease(context.Background(), gh, "o/app", "v1.0.0", asset, p, filepath.Join(dir, "sums.txt"))
		return got, p, err
	}

	t.Run("matching digest", func(t *testing.T) {
		got, _, err := run(t, "sha256:"+good)
		if err != nil || got != good {
			t.Fatalf("got %q, %v", got, err)
		}
	})
	t.Run("mismatching digest", func(t *testing.T) {
		if _, _, err := run(t, "sha256:"+hex.EncodeToString(make([]byte, 32))); err == nil {
			t.Fatal("expected error")
		}
	})
	t.Run("no digest declines", func(t *testing.T) {
		_, p, err := run(t, "")
		if err == nil {
			t.Fatal("expected error")
		}
		if _, statErr := os.Stat(p); statErr == nil {
			t.Error("archive should be deleted")
		}
	})
}
