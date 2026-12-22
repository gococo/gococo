//go:build !linux || !cgo

package agent

func nativeDumpAll(_ string) nativeDumpResult {
	return nativeDumpResult{available: false}
}

func nativeResetAll() nativeResetResult {
	return nativeResetResult{}
}
