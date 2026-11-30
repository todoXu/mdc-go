// Package tray 在 Windows 通知区域显示一个图标，让服务在后台常驻。
//
// 只用于 Windows：其他平台 Supported 返回 false，Run 什么也不做，调用方可以无条件调用。
package tray

// Options 是托盘图标的行为设置。
type Options struct {
	// Tooltip 是鼠标悬停时显示的提示，通常包含版本号和访问地址。
	Tooltip string
	// OpenURL 是点击「打开管理页面」时用默认浏览器打开的地址。
	OpenURL string
	// KeepConsole 为 true 时不隐藏控制台窗口，方便调试。
	KeepConsole bool
	// OnQuit 在用户点「退出」时调用，一般用来取消服务运行的 context。
	OnQuit func()
}
