package registry

import (
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestNewWithCredentials(t *testing.T) {
	const username, password = "robot$team+publisher", "test-token"
	registry := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v2/test/packages/tags/list" {
			http.NotFound(w, r)
			return
		}
		user, pass, ok := r.BasicAuth()
		if !ok || user != username || pass != password {
			w.Header().Set("WWW-Authenticate", `Basic realm="OCI registry"`)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"name":"test/packages","tags":["package"]}`)
	}))
	defer registry.Close()
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	pemData := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: registry.Certificate().Raw})
	if err := os.WriteFile(caFile, pemData, 0o600); err != nil {
		t.Fatal(err)
	}
	client, err := NewWithCredentials(registry.URL, caFile, username, password)
	if err != nil {
		t.Fatal(err)
	}
	repo, err := client.Repository("test/packages")
	if err != nil {
		t.Fatal(err)
	}
	var tags []string
	err = repo.Tags(t.Context(), "", func(page []string) error {
		tags = append(tags, page...)
		return nil
	})
	if err != nil || !slices.Equal(tags, []string{"package"}) {
		t.Fatalf("tags = %v, err = %v", tags, err)
	}
	if _, err := NewWithCredentials("http://127.0.0.1:5000", "", username, password); err == nil {
		t.Fatal("accepted credentials for a plaintext endpoint")
	}
}
