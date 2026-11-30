//go:build !windows

package tray

// Supported 报告当前平台是否支持托盘图标。
func Supported() bool { return false }

// Run 在非 Windows 平台什么也不做。
func Run(Options) error { return nil }
