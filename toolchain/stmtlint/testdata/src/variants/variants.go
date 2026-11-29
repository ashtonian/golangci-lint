package variants

func probe() int { return 1 }

// The test variant of the package sees the status its test file declares, the package alone
// doesn't; the clause keeps its name in both, so the two plans for this file agree.
func ready() bool {
	if status := probe(); status != 1 { // want "init clause in if header"
		return false
	}
	return true
}
