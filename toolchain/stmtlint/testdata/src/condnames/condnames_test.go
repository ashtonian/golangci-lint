package condnames

import "testing"

// A condition whose branch reports a test failure is unexpected,
func TestCount(t *testing.T) {
	err := probeErr()
	if err != nil || hits() != 1 { // want "call in if condition"
		t.Fatalf("hits: %v", err)
	}
	if hits() > 2 || hits() < 0 { // want "call in if condition" "call in if condition"
		t.Errorf("hits out of range")
		return
	}
}

// one whose branch skips the test is skip,
func TestSkipped(t *testing.T) {
	if testing.Short() || hits() == 0 { // want "call in if condition"
		t.Skip("short")
	}
}
