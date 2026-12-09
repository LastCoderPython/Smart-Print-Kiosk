// Package api — file upload handler for the captive portal.
//
// This is the HTTP endpoint that the phone's captive portal popup POSTs
// the document to. It:
//  1. Enforces a hard file size limit (50MB) BEFORE any parsing.
//  2. Validates the file type by checking magic bytes (not just extension).
//  3. Resolves the uploader's MAC from AP truth (dnsmasq leases) — never
//     from client-supplied form fields. Unknown device → 409.
//  4. Streams the file to tmpfs (never touches the SD card).
//  5. Triggers MAC eviction AFTER the file is confirmed safe in tmpfs.
//  6. Returns the session token to the phone.
package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"

	"github.com/google/uuid"
	"github.com/smart-print-kiosk/edge/internal/network"
)

const (
	maxUploadBytes = 50 << 20 // 50 MB hard limit
	tmpfsRoot      = "/kiosk-tmp"
)

// allowedMagicBytes maps supported MIME types to their file signatures.
// We check magic bytes, NOT file extensions (extensions are trivially spoofed).
var allowedMagicBytes = map[string][]byte{
	"application/pdf": {0x25, 0x50, 0x44, 0x46}, // %PDF
	"application/vnd.openxmlformats-officedocument.wordprocessingml.document":   {0x50, 0x4B, 0x03, 0x04}, // docx (ZIP)
	"application/vnd.openxmlformats-officedocument.presentationml.presentation": {0x50, 0x4B, 0x03, 0x04}, // pptx (ZIP)
	"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet":         {0x50, 0x4B, 0x03, 0x04}, // xlsx (ZIP)
}

// UploadResponse is returned to the phone after a successful upload.
type UploadResponse struct {
	SessionID string `json:"session_id"`
	JobID     string `json:"job_id"`
	Message   string `json:"message"`
}

// JobCreator is the seam into the job lifecycle: the server creates the
// ledger job (JOB_CREATED → JOB_UPLOADED) once the file is safely in tmpfs,
// and kicks off the async pipeline. The upload handler stays thin.
type JobCreator interface {
	CreateJob(sessionID string) (jobID string, err error)
}

// UploadHandler handles multipart file uploads from the captive portal popup.
type UploadHandler struct {
	net     network.NetworkManager
	jobs    JobCreator
	tmpRoot string
}

// NewUploadHandler creates an UploadHandler wired to the given network
// manager, job creator, and tmpfs root.
func NewUploadHandler(net network.NetworkManager, jobs JobCreator, tmpRoot string) *UploadHandler {
	return &UploadHandler{net: net, jobs: jobs, tmpRoot: tmpRoot}
}

// NewUploadHandlerForTest is an alias kept for test readability.
func NewUploadHandlerForTest(net network.NetworkManager, jobs JobCreator, tmpRoot string) *UploadHandler {
	return NewUploadHandler(net, jobs, tmpRoot)
}

// ServeHTTP handles POST /session/file
func (h *UploadHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	// ─── SIZE LIMIT FIRST, before ANY parsing ─────────────────────────────
	// (r.FormValue / ParseMultipartForm consume the body — the reader must
	// be capped before the first read, or the limit protects nothing.)
	r.Body = http.MaxBytesReader(w, r.Body, maxUploadBytes)
	if err := r.ParseMultipartForm(10 << 20); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			slog.Warn("Upload rejected: file too large", "remote", r.RemoteAddr)
			writeError(w, http.StatusRequestEntityTooLarge, "DOC_TOO_LARGE", "File must be under 50MB")
			return
		}
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}

	file, header, err := r.FormFile("file")
	if err != nil {
		http.Error(w, "missing file field", http.StatusBadRequest)
		return
	}
	defer file.Close()

	// Read magic bytes to validate file type
	magic := make([]byte, 4)
	if _, err := io.ReadFull(file, magic); err != nil {
		writeError(w, http.StatusBadRequest, "DOC_MALFORMED", "File is empty or truncated")
		return
	}
	if !isSupportedFileType(magic) {
		slog.Warn("Upload rejected: unsupported file type", "remote", r.RemoteAddr, "filename_len", len(header.Filename))
		// NOTE: filename is intentionally NOT logged for privacy
		writeError(w, http.StatusUnsupportedMediaType, "DOC_UNSUPPORTED", "Only PDF, DOCX, PPTX, and XLSX files are supported")
		return
	}

	// Seek back to start after reading magic bytes
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	// ─── IDENTIFY THE DEVICE (never trust a form field) ───────────────────
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	clientMAC, err := h.net.MACForIP(host)
	if err != nil {
		// W1-3: fast, clear failure — the phone reconnects and retries,
		// instead of uploading into a payment that can never work.
		slog.Warn("Upload rejected: could not identify device", "remote", r.RemoteAddr, "error", err)
		writeError(w, http.StatusConflict, "DEV_UNIDENTIFIED", "Couldn't identify your device. Reconnect to the kiosk Wi-Fi and retry.")
		return
	}

	// Generate session ID and create a job directory in tmpfs
	sessionID := uuid.New().String()
	jobDir := filepath.Join(h.tmpRoot, sessionID)
	if err := os.MkdirAll(jobDir, 0o700); err != nil {
		slog.Error("Failed to create job tmpfs dir", "session_id", sessionID, "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}

	// Stream upload directly to tmpfs — no SD card writes
	destPath := filepath.Join(jobDir, "raw_upload")
	dest, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		slog.Error("Failed to create tmpfs file", "session_id", sessionID, "error", err)
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	defer dest.Close()

	written, err := io.Copy(dest, file)
	if err != nil {
		slog.Error("Upload stream failed", "session_id", sessionID, "written", written, "error", err)
		os.RemoveAll(jobDir) // wipe partial upload
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "DOC_TOO_LARGE", "File must be under 50MB")
			return
		}
		http.Error(w, "upload failed", http.StatusInternalServerError)
		return
	}

	slog.Info("Upload complete",
		"session_id", sessionID,
		"bytes", written,
		"mac", clientMAC,
		// filename is INTENTIONALLY NOT logged for privacy
	)

	// ─── CREATE THE JOB (ledger: JOB_CREATED → JOB_UPLOADED) ───────────────
	// The server kicks off the async pipeline (convert → price → QR → print).
	jobID, err := h.jobs.CreateJob(sessionID)
	if err != nil {
		slog.Error("Failed to create job", "session_id", sessionID, "error", err)
		os.RemoveAll(jobDir)
		http.Error(w, `{"error":"JOB_NOT_CREATED","message":"The kiosk could not start your job. Please try again."}`, http.StatusInternalServerError)
		return
	}

	// ─── KICK THE CLIENT OFF Wi-Fi ─────────────────────────────────────────
	// File is now safely in tmpfs. Boot the phone back to 4G/5G so UPI works.
	go func() {
		if err := h.net.KickClient(clientMAC); err != nil {
			slog.Error("Failed to kick client", "mac", clientMAC, "error", err)
		}
	}()

	// Return job id to the phone (shown on the success screen)
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	fmt.Fprintf(w, `{"session_id":%q,"job_id":%q,"message":"Upload complete. Check the kiosk screen to pay and print."}`, sessionID, jobID)
}

// writeError emits the standard JSON error envelope with a stable code.
func writeError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"error": code, "message": message})
}

// isSupportedFileType checks if the first 4 bytes match any allowed magic sequence.
func isSupportedFileType(magic []byte) bool {
	for _, sig := range allowedMagicBytes {
		if len(magic) >= len(sig) {
			match := true
			for i, b := range sig {
				if magic[i] != b {
					match = false
					break
				}
			}
			if match {
				return true
			}
		}
	}
	return false
}
