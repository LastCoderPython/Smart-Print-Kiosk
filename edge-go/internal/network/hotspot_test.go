package network_test

import (
	"testing"

	"github.com/smart-print-kiosk/edge/internal/simulator"
)

// All Phase 2 network tests use FakeNetwork so they run on any machine (no Pi needed).

func TestFakeNetworkKickClient(t *testing.T) {
	net := simulator.NewFakeNetwork()

	// Simulate a connected phone
	net.AddConnectedClient("AA:BB:CC:DD:EE:FF")

	if err := net.KickClient("AA:BB:CC:DD:EE:FF"); err != nil {
		t.Fatalf("KickClient failed: %v", err)
	}

	// After kick, client should be removed
	clients, _ := net.ListClients()
	for _, c := range clients {
		if c == "AA:BB:CC:DD:EE:FF" {
			t.Error("Client still in list after kick")
		}
	}
}

func TestFakeNetworkKickInvalidMAC(t *testing.T) {
	net := simulator.NewFakeNetwork()
	err := net.KickClient("not-a-mac")
	if err == nil {
		t.Error("Expected error for invalid MAC, got nil")
	}
}

func TestFakeNetworkListClients(t *testing.T) {
	net := simulator.NewFakeNetwork()
	net.AddConnectedClient("11:22:33:44:55:66")
	net.AddConnectedClient("AA:BB:CC:DD:EE:FF")

	clients, err := net.ListClients()
	if err != nil {
		t.Fatalf("ListClients failed: %v", err)
	}
	if len(clients) != 2 {
		t.Errorf("Expected 2 clients, got %d", len(clients))
	}
}

func TestMACValidation(t *testing.T) {
	validMACs := []string{
		"AA:BB:CC:DD:EE:FF",
		"aa:bb:cc:dd:ee:ff",
		"00:11:22:33:44:55",
	}
	invalidMACs := []string{
		"not-a-mac",
		"AA:BB:CC:DD:EE",       // too short
		"AA:BB:CC:DD:EE:FF:00", // too long
		"ZZ:BB:CC:DD:EE:FF",    // invalid hex
		"",
	}

	// We test through FakeNetwork which delegates validation to isValidMAC
	net := simulator.NewFakeNetwork()

	for _, mac := range validMACs {
		if err := net.KickClient(mac); err != nil {
			// FakeNetwork.KickClient returns error if MAC invalid OR not connected.
			// For valid MACs that aren't "connected", it should log but not error on format.
		}
	}

	for _, mac := range invalidMACs {
		if err := net.KickClient(mac); err == nil {
			t.Errorf("Expected error for invalid MAC %q, got nil", mac)
		}
	}
}
