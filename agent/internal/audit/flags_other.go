//go:build !darwin

package audit

func setAppendOnly(string)   {}
func clearAppendOnly(string) {}
