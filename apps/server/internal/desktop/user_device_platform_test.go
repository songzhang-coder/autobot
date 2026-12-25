package desktop

import (
	"testing"
)

func TestFindPlatformDevice(t *testing.T) {
	ubuntu := UserDeviceRecord{DeviceID: "rt-0123456789abcdef", ManagedByPlatform: true, OSHint: "linux", PlatformFlavor: PlatformFlavorUbuntu}
	kylinTicket := installTicket{Token: "tok", ManagedByPlatform: true, OSHint: "linux", PlatformFlavor: PlatformFlavorKylin}
	plain := UserDeviceRecord{DeviceID: "rt-fedcba9876543210", Label: "本机"}

	for _, tc := range []struct {
		name    string
		devices []UserDeviceRecord
		tickets []installTicket
		want    string
		found   bool
		check   func(t *testing.T, got UserDeviceRecord)
	}{
		{name: "empty", want: PlatformFlavorUbuntu, found: false},
		{
			name:    "device wins over ticket",
			devices: []UserDeviceRecord{ubuntu},
			tickets: []installTicket{{Token: "old", ManagedByPlatform: true, OSHint: "linux", PlatformFlavor: PlatformFlavorUbuntu}},
			want:    PlatformFlavorUbuntu,
			found:   true,
			check: func(t *testing.T, got UserDeviceRecord) {
				if got.DeviceID != "rt-0123456789abcdef" {
					t.Fatalf("deviceId = %q", got.DeviceID)
				}
			},
		},
		{
			name:    "ticket without device",
			tickets: []installTicket{kylinTicket},
			want:    PlatformFlavorKylin,
			found:   true,
			check: func(t *testing.T, got UserDeviceRecord) {
				if got.Token != "tok" || got.DeviceID != "" {
					t.Fatalf("record = %+v", got)
				}
			},
		},
		{
			name:    "flavor mismatch",
			devices: []UserDeviceRecord{ubuntu},
			tickets: nil,
			want:    PlatformFlavorKylin,
			found:   false,
		},
		{
			name:    "managed linux only",
			devices: []UserDeviceRecord{plain, {DeviceID: "rt-1111111111111111", ManagedByPlatform: true, OSHint: "darwin", PlatformFlavor: PlatformFlavorUbuntu}},
			want:    PlatformFlavorUbuntu,
			found:   false,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := findPlatformDevice(tc.devices, tc.tickets, tc.want, "")
			if ok != tc.found {
				t.Fatalf("found = %v, want %v", ok, tc.found)
			}
			if !tc.found {
				return
			}
			if tc.check != nil {
				tc.check(t, got)
			}
			if got.CreatedAt.IsZero() && got.Token == "" && got.DeviceID == "" {
				t.Fatalf("matched record looks empty: %+v", got)
			}
		})
	}
}
