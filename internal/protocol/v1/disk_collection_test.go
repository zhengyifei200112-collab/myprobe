package v1

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestDiskCollectionOptionalAndNoFabricatedZeros(t *testing.T) {
	now := time.Now().UTC()
	expiry := now.Add(time.Minute)
	r := Report{CapturedAt: now}
	raw, err := json.Marshal(r)
	if err != nil || strings.Contains(string(raw), "disk_collection") {
		t.Fatal("legacy/non-Windows wire changed")
	}
	for _, state := range []string{"pending", "unavailable"} {
		r.DiskCollection = &DiskCollection{State: state}
		if err = r.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	r.Disks = []DiskMetric{{Mount: "synthetic", TotalBytes: 4096, UsedBytes: 1024, UsagePercent: 25}}
	if r.Validate() == nil {
		t.Fatal("missing state with invented measurement accepted")
	}
	r.DiskCollection = &DiskCollection{State: "cached", ObservedAt: &now, ExpiresAt: &expiry}
	if err = r.Validate(); err != nil {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(r)
	var legacy struct {
		Disks []DiskMetric `json:"disks"`
	}
	if json.Unmarshal(raw, &legacy) != nil || len(legacy.Disks) != 1 {
		t.Fatal("additive status broke legacy decoding")
	}
	r.Disks[0] = DiskMetric{Mount: "synthetic"}
	if r.Validate() == nil {
		t.Fatal("unmeasured zero capacity accepted as a cache observation")
	}
	r.Disks[0] = DiskMetric{Mount: "synthetic", TotalBytes: 4096}
	expiry = now.Add(2 * time.Minute)
	if r.Validate() == nil {
		t.Fatal("unbounded stale cache accepted")
	}
}
