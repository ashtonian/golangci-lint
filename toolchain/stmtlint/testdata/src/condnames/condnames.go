package condnames

import "errors"

// A whole condition is named after what it decides.

func hits() int { return 0 }

func probeErr() error { return nil }

// err != nil || ... is failed, and errors checked against nil, and nothing else, are ok.
func outcome(a, b error) int {
	if errors.Unwrap(a) != nil || hits() > 0 { // want "call in if condition" "call in if condition"
		return 1
	}
	if probeErr() == nil && errors.Unwrap(b) == nil { // want "call in if condition" "call in if condition"
		return 2
	}
	return 0
}
