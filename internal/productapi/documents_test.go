package productapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/khangdoan514/hacktx-2026/internal/organization"
	"github.com/khangdoan514/hacktx-2026/internal/platform"
	"github.com/khangdoan514/hacktx-2026/internal/platform/testdb"
)

func TestFilesStayWithTheirOwner(t *testing.T) {
	db := testdb.DB(t)
	parent := t.TempDir()
	storage := filepath.Join(parent, "storage")
	cfg := platform.Config{Environment: "test", AllowLocalAuth: true, AgentExecutionMode: "dummy",
		JWTSecret: "test-secret-test-secret-test-secret", JWTIssuer: "http://127.0.0.1/test-auth", JWTAudience: "authenticated", StorageDir: storage}
	if err := organization.Seed(context.Background(), db); err != nil {
		t.Fatal(err)
	}
	server, _, err := Wire(context.Background(), cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	app := httptest.NewServer(server.Handler())
	defer app.Close()
	ada, bao := login(t, app.URL, "ada.hardware@nmc2.test"), login(t, app.URL, "bao.ai@nmc2.test")
	put := func(token, id, body string) int {
		req, _ := http.NewRequest(http.MethodPut, app.URL+"/api/v1/documents/"+id+"/bytes", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	var request, file struct{ ID string }
	must(t, app.URL, ada, http.MethodPost, "/api/v1/requests", map[string]string{"title": "Files", "outcome": "Stored safely"}, &request)
	must(t, app.URL, ada, http.MethodPost, "/api/v1/requests/"+request.ID+"/documents", map[string]string{"filename": "a\"; x=\r\n.txt"}, &file)

	if got := put(ada, "..%2Fescaped", "x"); got != http.StatusNotFound {
		t.Fatalf("traversal = %d", got)
	}
	if _, err := os.Stat(filepath.Join(parent, "escaped")); err == nil {
		t.Fatal("wrote outside the storage directory")
	}
	if got := put(bao, file.ID, "theirs"); got != http.StatusNotFound {
		t.Fatalf("someone else's file = %d", got)
	}
	if got := put(ada, file.ID, strings.Repeat("x", 5<<20+1)); got != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized = %d", got)
	}
	if got := put(ada, file.ID, "mine"); got != http.StatusOK {
		t.Fatalf("owner = %d", got)
	}
	sum := sha256.Sum256([]byte("mine"))
	must(t, app.URL, ada, http.MethodPost, "/api/v1/documents/"+file.ID+"/finalize", map[string]string{"checksum": hex.EncodeToString(sum[:])}, nil)
	if got := put(ada, file.ID, "changed"); got != http.StatusConflict {
		t.Fatalf("finalized file = %d", got)
	}
	req, _ := http.NewRequest(http.MethodGet, app.URL+"/api/v1/documents/"+file.ID, nil)
	req.Header.Set("Authorization", "Bearer "+ada)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	if !bytes.Equal(data, []byte("mine")) || resp.Header.Get("x") != "" || !strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment") {
		t.Fatalf("download %q %v", data, resp.Header)
	}
}
