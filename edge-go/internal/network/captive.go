// Package network — captive portal HTTP handler.
//
// When a phone connects to the Pi's Wi-Fi hotspot, the phone OS pings a
// known URL (e.g. captive.apple.com) to detect internet access. Because
// dnsmasq resolves ALL DNS to the Pi's IP, the Pi's HTTP server receives
// this probe and responds with a 302 redirect. The phone OS interprets the
// redirect as a "captive portal" and opens a popup browser pointing to our
// upload app.
package network

import (
	"log/slog"
	"net/http"
	"strings"
)

// knownCaptiveProbeHosts lists the URLs used by major OS vendors to
// detect captive portals. The Pi must intercept these.
var knownCaptiveProbeHosts = []string{
	// Apple iOS / macOS
	"captive.apple.com",
	"www.apple.com",
	// Android / Chrome
	"connectivitycheck.gstatic.com",
	"www.google.com",
	"clients3.google.com",
	// Windows
	"www.msftncsi.com",
	"ipv6.msftncsi.com",
	// Firefox
	"detectportal.firefox.com",
	// Ubuntu
	"connectivity-check.ubuntu.com",
}

// uploadAppURL is the URL inside the captive portal popup that serves the React upload app.
// This must be the Pi's own IP on the AP interface.
const uploadAppURL = "http://192.168.4.1:8080/upload"

// CaptivePortalHandler handles ALL incoming HTTP requests on the AP interface.
//
// Logic:
//   1. If the request looks like a captive portal probe from iOS/Android/Windows:
//      → Respond with 302 to the upload app. The OS shows the popup immediately.
//   2. If the request is for /upload or /session/*:
//      → Pass through to the appropriate handler (served by the main mux).
//   3. Otherwise:
//      → Redirect to the upload app (catches any stray requests from the phone browser).
func CaptivePortalHandler(uploadHandler http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		// Strip port if present
		if idx := strings.LastIndex(host, ":"); idx != -1 {
			host = host[:idx]
		}

		if isCaptiveProbe(host, r.URL.Path) {
			slog.Info("Captive portal probe intercepted",
				"host", r.Host,
				"path", r.URL.Path,
				"ua", r.Header.Get("User-Agent"),
			)
			// This 302 is what triggers the OS captive portal popup.
			http.Redirect(w, r, uploadAppURL, http.StatusFound)
			return
		}

		// Serve the upload app for all other requests on the AP interface
		uploadHandler.ServeHTTP(w, r)
	})
}

// isCaptiveProbe returns true if the request host + path matches a known
// OS captive portal detection pattern.
func isCaptiveProbe(host, path string) bool {
	for _, probeHost := range knownCaptiveProbeHosts {
		if strings.EqualFold(host, probeHost) {
			return true
		}
	}

	// Apple also uses specific paths on its own IP addresses
	appleProbe := []string{
		"/hotspot-detect.html",
		"/library/test/success.html",
		"/generate_204",    // Android / Chrome
		"/ncsi.txt",        // Windows
		"/connecttest.txt", // Windows
	}
	for _, p := range appleProbe {
		if strings.EqualFold(path, p) {
			return true
		}
	}

	return false
}
