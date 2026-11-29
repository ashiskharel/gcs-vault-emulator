package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGCSVaultEmulatorLifecycleAndTraversalGuard(t *testing.T) {
	emu, err := newEmulator(t.TempDir())
	if err != nil {
		t.Fatalf("newEmulator: %v", err)
	}
	h := emu.routes()

	// 1. Reject traversal path via query param & URL-encoded path
	req := httptest.NewRequest(http.MethodPost, "/upload/storage/v1/b/nepal-tourism-passports-dev/o?name=../../evil.txt", bytes.NewBufferString("bad"))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on traversal query name, got %d", rec.Code)
	}

	// 2. Upload object via GCS JSON upload route
	req = httptest.NewRequest(http.MethodPost, "/upload/storage/v1/b/nepal-tourism-passports-dev/o?name=tenants/a/passport.jpg", bytes.NewBufferString("passport-bytes"))
	req.Header.Set("Content-Type", "image/jpeg")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on upload, got %d: %s", rec.Code, rec.Body.String())
	}

	// 3. Download media
	req = httptest.NewRequest(http.MethodGet, "/nepal-tourism-passports-dev/tenants/a/passport.jpg", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "passport-bytes" {
		t.Fatalf("expected 200 passport-bytes, got %d %q", rec.Code, rec.Body.String())
	}

	// 4. Delete object (consent revocation purge)
	req = httptest.NewRequest(http.MethodDelete, "/nepal-tourism-passports-dev/tenants/a/passport.jpg", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 on delete, got %d", rec.Code)
	}

	// 5. Confirm 404 after purge
	req = httptest.NewRequest(http.MethodGet, "/nepal-tourism-passports-dev/tenants/a/passport.jpg", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after delete, got %d", rec.Code)
	}
}
