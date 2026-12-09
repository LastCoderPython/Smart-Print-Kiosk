package network_test

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/smart-print-kiosk/edge/internal/network"
)

// dummyHandler is a simple upstream handler used to verify non-probe requests pass through.
var dummyHandler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	w.Write([]byte("upload-app"))
})

func TestCaptivePortalProbe_iOS(t *testing.T) {
	handler := network.CaptivePortalHandler(dummyHandler)

	// Simulate iOS captive portal detection probe
	req := httptest.NewRequest(http.MethodGet, "http://captive.apple.com/hotspot-detect.html", nil)
	req.Host = "captive.apple.com"
	w := httptest.NewRecorder()

	handler.ServeHTTP(w, req)

	if w.Code != http.StatusFound {
		t.Errorf("Expected 302 redirect for iOS probe, got %d", w.Code)
	}
	location := w.Header().Get("Location")
	if location != "http://192.168.4.1:8080/upload" {
		t.Errorf("Expected redirect to upload app, got %q", location)
	}
}

func TestCaptivePortalProbe_Android(t *testing.T) {
	handler := network.CaptivePortalHandler(dummyHandler)

	req := httptest.NewRequest(http.MethodGet, "http://connectivitycheck.gstatic.com/generate_204", nil)
	req.Host = "connectivitycheck.gstatic.com"
	w := httptest.NewRecorder()

	handler.ServeHTTP(w, req)

	if w.Code != http.StatusFound {
		t.Errorf("Expected 302 redirect for Android probe, got %d", w.Code)
	}
}

func TestCaptivePortalProbe_Windows(t *testing.T) {
	handler := network.CaptivePortalHandler(dummyHandler)

	req := httptest.NewRequest(http.MethodGet, "http://www.msftncsi.com/ncsi.txt", nil)
	req.Host = "www.msftncsi.com"
	w := httptest.NewRecorder()

	handler.ServeHTTP(w, req)

	if w.Code != http.StatusFound {
		t.Errorf("Expected 302 redirect for Windows probe, got %d", w.Code)
	}
}

func TestNonProbeRequest_PassesThrough(t *testing.T) {
	handler := network.CaptivePortalHandler(dummyHandler)

	// Normal request from the phone's browser to our upload app
	req := httptest.NewRequest(http.MethodGet, "http://192.168.4.1:8080/upload", nil)
	req.Host = "192.168.4.1:8080"
	w := httptest.NewRecorder()

	handler.ServeHTTP(w, req)

	// Should pass through to dummyHandler (200, not redirect)
	if w.Code != http.StatusOK {
		t.Errorf("Expected 200 for non-probe request, got %d", w.Code)
	}
	if w.Body.String() != "upload-app" {
		t.Errorf("Expected upload app body, got %q", w.Body.String())
	}
}

func TestCaptivePortalProbe_ApplePath(t *testing.T) {
	handler := network.CaptivePortalHandler(dummyHandler)

	// Apple probes /hotspot-detect.html on various hosts
	req := httptest.NewRequest(http.MethodGet, "http://192.168.4.1/hotspot-detect.html", nil)
	req.Host = "192.168.4.1"
	w := httptest.NewRecorder()

	handler.ServeHTTP(w, req)

	// Path-based probe should also redirect
	if w.Code != http.StatusFound {
		t.Errorf("Expected 302 for path-based Apple probe, got %d", w.Code)
	}
}
