package mobile

import "testing"

func TestCCovStartError(t *testing.T) {
	t.Cleanup(Stop)
	if url, err := Start(""); err == nil || url != "" {
		t.Fatalf("Start with no data directory = %q, %v", url, err)
	}
	mu.Lock()
	running := cur != nil
	mu.Unlock()
	if running {
		t.Fatal("a failed Start must not leave a server behind")
	}
}
