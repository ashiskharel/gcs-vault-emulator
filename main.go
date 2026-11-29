package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Minimal, zero-dependency, distroless-ready GCS Vault Emulator for Nepal Tourism OS.
// Supports bucket creation, media upload (POST /upload/storage/v1/b/{b}/o & PUT /{b}/{obj}),
// object metadata/media GET, immediate DELETE (consent revocation purge), and health checks.
type objectMeta struct {
	Bucket      string    `json:"bucket"`
	Name        string    `json:"name"`
	ContentType string    `json:"contentType"`
	Size        int64     `json:"size"`
	Updated     time.Time `json:"updated"`
}

type emulator struct {
	mu      sync.RWMutex
	dataDir string
	buckets map[string]map[string]objectMeta
}

func newEmulator(dataDir string) (*emulator, error) {
	cleaned := filepath.Clean(dataDir)
	if err := os.MkdirAll(cleaned, 0o700); err != nil { // #nosec G703 -- operator-configured local storage root
		return nil, err
	}
	return &emulator{
		dataDir: cleaned,
		buckets: map[string]map[string]objectMeta{
			"nepal-tourism-passports-dev": {},
		},
	}, nil
}

func (e *emulator) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", e.handleHealth)
	mux.HandleFunc("GET /storage/v1/b", e.handleListBuckets)
	mux.HandleFunc("POST /storage/v1/b", e.handleCreateBucket)
	mux.HandleFunc("GET /storage/v1/b/{bucket}/o", e.handleListObjects)
	mux.HandleFunc("POST /upload/storage/v1/b/{bucket}/o", e.handleUploadObject)
	mux.HandleFunc("GET /storage/v1/b/{bucket}/o/{object...}", e.handleGetObject)
	mux.HandleFunc("DELETE /storage/v1/b/{bucket}/o/{object...}", e.handleDeleteObject)
	mux.HandleFunc("PUT /{bucket}/{object...}", e.handleDirectPut)
	mux.HandleFunc("GET /{bucket}/{object...}", e.handleDirectGet)
	mux.HandleFunc("DELETE /{bucket}/{object...}", e.handleDirectDelete)
	return withSecurityHeaders(mux)
}

func withSecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Cache-Control", "no-store")
		next.ServeHTTP(w, r)
	})
}

func (e *emulator) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"service": "ntos-gcs-vault-emulator",
		"time":    time.Now().UTC().Format(time.RFC3339),
	})
}

func (e *emulator) handleListBuckets(w http.ResponseWriter, _ *http.Request) {
	e.mu.RLock()
	defer e.mu.RUnlock()
	items := make([]map[string]string, 0, len(e.buckets))
	for name := range e.buckets {
		items = append(items, map[string]string{"kind": "storage#bucket", "name": name})
	}
	writeJSON(w, http.StatusOK, map[string]any{"kind": "storage#buckets", "items": items})
}

func (e *emulator) handleCreateBucket(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || !isSafeSegment(body.Name) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "valid bucket name required"})
		return
	}
	e.mu.Lock()
	if _, ok := e.buckets[body.Name]; !ok {
		e.buckets[body.Name] = map[string]objectMeta{}
	}
	e.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]string{"kind": "storage#bucket", "name": body.Name})
}

func (e *emulator) handleListObjects(w http.ResponseWriter, r *http.Request) {
	bucket := r.PathValue("bucket")
	e.mu.RLock()
	objs, ok := e.buckets[bucket]
	e.mu.RUnlock()
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "bucket not found"})
		return
	}
	prefix := r.URL.Query().Get("prefix")
	items := make([]objectMeta, 0)
	e.mu.RLock()
	for name, meta := range objs {
		if prefix == "" || strings.HasPrefix(name, prefix) {
			items = append(items, meta)
		}
	}
	e.mu.RUnlock()
	writeJSON(w, http.StatusOK, map[string]any{"kind": "storage#objects", "items": items})
}

func (e *emulator) handleUploadObject(w http.ResponseWriter, r *http.Request) {
	bucket := r.PathValue("bucket")
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	e.storeObject(w, r, bucket, name)
}

func (e *emulator) handleDirectPut(w http.ResponseWriter, r *http.Request) {
	bucket := r.PathValue("bucket")
	name, _ := url.PathUnescape(r.PathValue("object"))
	e.storeObject(w, r, bucket, name)
}

func (e *emulator) storeObject(w http.ResponseWriter, r *http.Request, bucket, name string) {
	if !isSafeSegment(bucket) || !isSafeObjectName(name) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid bucket or object name"})
		return
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, 10<<20))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed reading body"})
		return
	}
	relPath := filepath.Join(bucket, filepath.FromSlash(name))
	if err := e.writeUnderRoot(relPath, data); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}

	ct := r.Header.Get("Content-Type")
	if ct == "" {
		ct = "application/octet-stream"
	}
	meta := objectMeta{
		Bucket:      bucket,
		Name:        name,
		ContentType: ct,
		Size:        int64(len(data)),
		Updated:     time.Now().UTC(),
	}
	e.mu.Lock()
	if _, ok := e.buckets[bucket]; !ok {
		e.buckets[bucket] = map[string]objectMeta{}
	}
	e.buckets[bucket][name] = meta
	e.mu.Unlock()
	writeJSON(w, http.StatusOK, meta)
}

func (e *emulator) handleGetObject(w http.ResponseWriter, r *http.Request) {
	bucket := r.PathValue("bucket")
	name, _ := url.PathUnescape(r.PathValue("object"))
	e.readObject(w, r, bucket, name, r.URL.Query().Get("alt") == "media")
}

func (e *emulator) handleDirectGet(w http.ResponseWriter, r *http.Request) {
	bucket := r.PathValue("bucket")
	name, _ := url.PathUnescape(r.PathValue("object"))
	e.readObject(w, r, bucket, name, true)
}

func (e *emulator) readObject(w http.ResponseWriter, r *http.Request, bucket, name string, media bool) {
	if !isSafeSegment(bucket) || !isSafeObjectName(name) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid path"})
		return
	}
	e.mu.RLock()
	meta, ok := e.buckets[bucket][name]
	e.mu.RUnlock()
	if !ok {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "object not found"})
		return
	}
	if !media {
		writeJSON(w, http.StatusOK, meta)
		return
	}
	relPath := filepath.Join(bucket, filepath.FromSlash(name))
	data, err := e.readUnderRoot(relPath)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "object bytes missing"})
		return
	}
	w.Header().Set("Content-Type", meta.ContentType)
	w.Header().Set("Content-Disposition", "attachment")
	http.ServeContent(w, r, filepath.Base(name), meta.Updated, bytes.NewReader(data))
}

func (e *emulator) handleDeleteObject(w http.ResponseWriter, r *http.Request) {
	bucket := r.PathValue("bucket")
	name, _ := url.PathUnescape(r.PathValue("object"))
	e.deleteObject(w, bucket, name)
}

func (e *emulator) handleDirectDelete(w http.ResponseWriter, r *http.Request) {
	bucket := r.PathValue("bucket")
	name, _ := url.PathUnescape(r.PathValue("object"))
	e.deleteObject(w, bucket, name)
}

func (e *emulator) deleteObject(w http.ResponseWriter, bucket, name string) {
	if !isSafeSegment(bucket) || !isSafeObjectName(name) {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid path"})
		return
	}
	relPath := filepath.Join(bucket, filepath.FromSlash(name))
	_ = e.removeUnderRoot(relPath)
	e.mu.Lock()
	if objs, ok := e.buckets[bucket]; ok {
		delete(objs, name)
	}
	e.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (e *emulator) writeUnderRoot(relPath string, data []byte) error {
	root, err := os.OpenRoot(e.dataDir)
	if err != nil {
		return err
	}
	defer root.Close()
	dir := filepath.Dir(relPath)
	if dir != "." && dir != "" {
		if err := root.MkdirAll(dir, 0o700); err != nil {
			return err
		}
	}
	return root.WriteFile(relPath, data, 0o600)
}

func (e *emulator) readUnderRoot(relPath string) ([]byte, error) {
	root, err := os.OpenRoot(e.dataDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return root.ReadFile(relPath)
}

func (e *emulator) removeUnderRoot(relPath string) error {
	root, err := os.OpenRoot(e.dataDir)
	if err != nil {
		return err
	}
	defer root.Close()
	return root.Remove(relPath)
}

func isSafeSegment(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	for _, r := range s {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_') {
			return false
		}
	}
	return true
}

func isSafeObjectName(s string) bool {
	if len(s) == 0 || len(s) > 512 {
		return false
	}
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, "\\") || strings.Contains(s, "..") || strings.ContainsRune(s, '\\') {
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	port := os.Getenv("PORT")
	if port == "" {
		port = "4443"
	}
	dataDir := os.Getenv("DATA_DIR")
	if dataDir == "" {
		dataDir = "/tmp/gcs-vault-data"
	}
	emu, err := newEmulator(dataDir)
	if err != nil {
		logger.Error("failed initializing emulator storage", "error", err)
		os.Exit(1)
	}
	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           emu.routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		logger.Info("ntos-gcs-vault-emulator listening", "port", port, "dataDir", dataDir)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			logger.Error("server error", "error", err)
			os.Exit(1)
		}
	}()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
}
