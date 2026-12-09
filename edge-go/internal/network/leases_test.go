package network

import (
	"testing"
)

func TestParseLeasesNormal(t *testing.T) {
	data := []byte("1732250000 aa:bb:cc:dd:ee:ff 192.168.4.50 android-1 01:aa:bb:cc:dd:ee:ff\n" +
		"1732250000 11:22:33:44:55:66 192.168.4.51 * *\n")
	leases, err := ParseLeases(data)
	if err != nil {
		t.Fatal(err)
	}
	if leases["192.168.4.50"] != "aa:bb:cc:dd:ee:ff" {
		t.Errorf("ip .50 -> %q, want aa:bb:cc:dd:ee:ff", leases["192.168.4.50"])
	}
	if leases["192.168.4.51"] != "11:22:33:44:55:66" {
		t.Errorf("ip .51 -> %q, want 11:22:33:44:55:66", leases["192.168.4.51"])
	}
}

func TestParseLeasesEmptyFile(t *testing.T) {
	leases, err := ParseLeases([]byte(""))
	if err != nil {
		t.Fatalf("empty file: %v", err)
	}
	if len(leases) != 0 {
		t.Errorf("want empty map, got %v", leases)
	}
}

func TestParseLeasesMalformed(t *testing.T) {
	cases := map[string]string{
		"too few fields": "1732250000 aa:bb:cc:dd:ee:ff\n",
		"bad MAC":        "1732250000 nonsense 192.168.4.50 * *\n",
		"bad IP":         "1732250000 aa:bb:cc:dd:ee:ff not-an-ip * *\n",
	}
	for name, line := range cases {
		if _, err := ParseLeases([]byte(line)); err == nil {
			t.Errorf("%s: accepted %q", name, line)
		}
	}
}

func TestParseLeasesLookupMissIsHandledByCaller(t *testing.T) {
	leases, err := ParseLeases([]byte("1732250000 aa:bb:cc:dd:ee:ff 192.168.4.50 * *\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := leases["192.168.4.99"]; ok {
		t.Fatal("unexpected lease for unknown IP")
	}
	// The caller (MACForIP) turns a miss into DEV_UNIDENTIFIED — verified in api tests.
}
