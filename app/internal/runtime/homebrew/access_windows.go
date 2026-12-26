package homebrew

// There is no Homebrew on Windows.
func mayWrite(string) bool { return false }
