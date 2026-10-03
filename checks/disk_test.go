package checks

import (
	"context"
	"testing"
)

func TestDisk(t *testing.T) {
	r, err := Disk{Path: "/"}.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if pct, _ := r.Data["used_pct"].(float64); pct <= 0 || pct > 100 {
		t.Fatalf("used_pct = %v", r.Data["used_pct"])
	}
}
