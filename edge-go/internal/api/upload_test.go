package api_test

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/smart-print-kiosk/edge/internal/api"
	"github.com/smart-print-kiosk/edge/internal/simulator"
)

// stubJobCreator stands in for the server's job lifecycle in upload tests.
type stubJobCreator struct{}

func (stubJobCreator) CreateJob(sessionID string) (string, error) { return "J-TEST-001", nil }

// pdfBody builds a multipart body containing a small valid PDF.
func pdfBody(t *testing.T) (*bytes.Buffer, *multipart.Writer) {
	t.Helper()
	body := new(bytes.Buffer)
	writer := multipart.NewWriter(body)
	part, err := writer.CreateFormFile("file", "test.pdf")
	if err != nil {
		t.Fatal(err)
	}
	part.Write([]byte{0x25, 0x50, 0x44, 0x46, 0x2D}) // %PDF-
	part.Write([]byte("dummy content"))
	writer.Close()
	return body, writer
}

func doUpload(handler http.Handler, remoteAddr string, body *bytes.Buffer, contentType string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/session/file", body)
	req.Header.Set("Content-Type", contentType)
	req.RemoteAddr = remoteAddr
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	return w
}

func waitForKick(t *testing.T, net *simulator.FakeNetwork, mac string) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for !net.WasKicked(mac) {
		if time.Now().After(deadline) {
			t.Fatalf("MAC %s was not kicked within 2s", mac)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestUploadHandler_SuccessAutoLearnsDevice(t *testing.T) {
	net := simulator.NewFakeNetwork() // lenient: simulator mode
	tmpDir, _ := os.MkdirTemp("", "kiosk-tmp-*")
	defer os.RemoveAll(tmpDir)
	handler := api.NewUploadHandlerForTest(net, stubJobCreator{}, tmpDir)

	body, writer := pdfBody(t)
	w := doUpload(handler, "192.168.4.50:54321", body, writer.FormDataContentType())

	if w.Code != http.StatusAccepted {
		t.Fatalf("Expected 202, got %d. Body: %s", w.Code, w.Body.String())
	}

	// The uploader's MAC is resolved from the IP — auto-learned in lenient mode
	mac, err := net.MACForIP("192.168.4.50")
	if err != nil {
		t.Fatal(err)
	}
	waitForKick(t, net, mac)

	entries, _ := os.ReadDir(tmpDir)
	if len(entries) != 1 {
		t.Errorf("Expected 1 job directory, found %d", len(entries))
	}
}

func TestUploadHandler_MultiPhoneIsolation(t *testing.T) {
	net := simulator.NewFakeNetwork()
	net.AddConnectedClientWithIP("AA:BB:CC:DD:EE:FF", "192.168.4.50")
	net.AddConnectedClientWithIP("11:22:33:44:55:66", "192.168.4.51")
	tmpDir, _ := os.MkdirTemp("", "kiosk-tmp-*")
	defer os.RemoveAll(tmpDir)
	handler := api.NewUploadHandlerForTest(net, stubJobCreator{}, tmpDir)

	// A spoofed form field must be ignored entirely
	body := new(bytes.Buffer)
	writer := multipart.NewWriter(body)
	_ = writer.WriteField("mac_address", "AA:BB:CC:DD:EE:FF") // claim to be the OTHER phone
	part, _ := writer.CreateFormFile("file", "spoof.pdf")
	part.Write([]byte{0x25, 0x50, 0x44, 0x46, 0x2D})
	part.Write([]byte("x"))
	writer.Close()

	w := doUpload(handler, "192.168.4.51:54321", body, writer.FormDataContentType())
	if w.Code != http.StatusAccepted {
		t.Fatalf("Expected 202, got %d. Body: %s", w.Code, w.Body.String())
	}

	// ONLY the requester (11:…) is kicked — not the phone that lied in the form
	waitForKick(t, net, "11:22:33:44:55:66")
	time.Sleep(50 * time.Millisecond) // give any bogus kick a chance to (wrongly) fire
	if net.WasKicked("AA:BB:CC:DD:EE:FF") {
		t.Error("the OTHER phone was kicked — MAC is not being taken from AP truth")
	}
}

func TestUploadHandler_UnknownDeviceRejected(t *testing.T) {
	net := simulator.NewFakeNetwork()
	net.SetStrictIPResolution() // production behavior: no lease → no device
	tmpDir, _ := os.MkdirTemp("", "kiosk-tmp-*")
	defer os.RemoveAll(tmpDir)
	handler := api.NewUploadHandlerForTest(net, stubJobCreator{}, tmpDir)

	body, writer := pdfBody(t)
	w := doUpload(handler, "192.168.4.99:54321", body, writer.FormDataContentType())

	if w.Code != http.StatusConflict {
		t.Fatalf("Expected 409, got %d. Body: %s", w.Code, w.Body.String())
	}
	if !bytes.Contains(w.Body.Bytes(), []byte("DEV_UNIDENTIFIED")) {
		t.Errorf("Expected DEV_UNIDENTIFIED code, got: %s", w.Body.String())
	}

	// No job directory, no kick
	entries, _ := os.ReadDir(tmpDir)
	if len(entries) != 0 {
		t.Errorf("Expected 0 job directories, found %d", len(entries))
	}
	if kicked := net.KickedClients(); len(kicked) != 0 {
		t.Errorf("Expected no kicks, got %v", kicked)
	}
}

func TestUploadHandler_OversizedRejected(t *testing.T) {
	net := simulator.NewFakeNetwork()
	tmpDir, _ := os.MkdirTemp("", "kiosk-tmp-*")
	defer os.RemoveAll(tmpDir)
	handler := api.NewUploadHandlerForTest(net, stubJobCreator{}, tmpDir)

	// 51 MB of junk — the cap must fire during parsing, before any job dir
	body := new(bytes.Buffer)
	writer := multipart.NewWriter(body)
	part, _ := writer.CreateFormFile("file", "bomb.pdf")
	part.Write(bytes.Repeat([]byte{0x25, 0x50, 0x44, 0x46}, (51<<20)/4)) // starts with %PDF magic
	writer.Close()

	w := doUpload(handler, "192.168.4.50:54321", body, writer.FormDataContentType())

	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("Expected 413, got %d. Body: %s", w.Code, w.Body.String())
	}
	if !bytes.Contains(w.Body.Bytes(), []byte("DOC_TOO_LARGE")) {
		t.Errorf("Expected DOC_TOO_LARGE code, got: %s", w.Body.String())
	}
	entries, _ := os.ReadDir(tmpDir)
	if len(entries) != 0 {
		t.Errorf("Oversized upload created %d job directories (must be 0)", len(entries))
	}
}

func TestUploadHandler_InvalidMagicBytes(t *testing.T) {
	net := simulator.NewFakeNetwork()
	tmpDir, _ := os.MkdirTemp("", "kiosk-tmp-*")
	defer os.RemoveAll(tmpDir)
	handler := api.NewUploadHandlerForTest(net, stubJobCreator{}, tmpDir)

	body := new(bytes.Buffer)
	writer := multipart.NewWriter(body)
	part, _ := writer.CreateFormFile("file", "malicious.pdf")
	part.Write([]byte("This is a text file, not a PDF."))
	writer.Close()

	w := doUpload(handler, "192.168.4.50:54321", body, writer.FormDataContentType())
	if w.Code != http.StatusUnsupportedMediaType {
		t.Errorf("Expected 415, got %d. Body: %s", w.Code, w.Body.String())
	}
}

func TestUploadHandler_JobDirInTmpRoot(t *testing.T) {
	net := simulator.NewFakeNetwork()
	tmpDir, _ := os.MkdirTemp("", "kiosk-tmp-*")
	defer os.RemoveAll(tmpDir)
	handler := api.NewUploadHandlerForTest(net, stubJobCreator{}, tmpDir)

	body, writer := pdfBody(t)
	w := doUpload(handler, "192.168.4.50:1111", body, writer.FormDataContentType())
	if w.Code != http.StatusAccepted {
		t.Fatalf("Expected 202, got %d. Body: %s", w.Code, w.Body.String())
	}

	// The raw file exists inside the session directory
	matches, _ := filepath.Glob(filepath.Join(tmpDir, "*", "raw_upload"))
	if len(matches) != 1 {
		t.Errorf("Expected raw_upload in one session dir, got %v", matches)
	}
}
