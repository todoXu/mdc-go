//go:build windows

package tray

import (
	_ "embed"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"unsafe"
)

//go:embed icon.ico
var iconBytes []byte

const (
	wmNull        = 0x0000
	wmDestroy     = 0x0002
	wmCommand     = 0x0111
	wmLButtonUp   = 0x0202
	wmRButtonUp   = 0x0205
	wmContextMenu = 0x007B
	// trayMessage 是托盘图标的回调消息，WM_APP+1。
	trayMessage = 0x8000 + 1

	mfString    = 0x0000
	mfSeparator = 0x0800

	tpmLeftAlign   = 0x0000
	tpmRightButton = 0x0002

	nimAdd     = 0x00000000
	nimDelete  = 0x00000002
	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004

	imageIcon       = 1
	lrLoadFromFile  = 0x0010
	iconApplication = 32512

	swHide = 0
	swShow = 5

	menuOpen    = 1
	menuConsole = 2
	menuQuit    = 3
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	procRegisterClassExW    = user32.NewProc("RegisterClassExW")
	procCreateWindowExW     = user32.NewProc("CreateWindowExW")
	procDefWindowProcW      = user32.NewProc("DefWindowProcW")
	procGetMessageW         = user32.NewProc("GetMessageW")
	procTranslateMessage    = user32.NewProc("TranslateMessage")
	procDispatchMessageW    = user32.NewProc("DispatchMessageW")
	procPostQuitMessage     = user32.NewProc("PostQuitMessage")
	procDestroyWindow       = user32.NewProc("DestroyWindow")
	procCreatePopupMenu     = user32.NewProc("CreatePopupMenu")
	procAppendMenuW         = user32.NewProc("AppendMenuW")
	procTrackPopupMenu      = user32.NewProc("TrackPopupMenu")
	procDestroyMenu         = user32.NewProc("DestroyMenu")
	procSetForegroundWindow = user32.NewProc("SetForegroundWindow")
	procGetCursorPos        = user32.NewProc("GetCursorPos")
	procLoadImageW          = user32.NewProc("LoadImageW")
	procLoadIconW           = user32.NewProc("LoadIconW")
	procDestroyIcon         = user32.NewProc("DestroyIcon")
	procShowWindow          = user32.NewProc("ShowWindow")
	procIsWindowVisible     = user32.NewProc("IsWindowVisible")
	procPostMessageW        = user32.NewProc("PostMessageW")

	procGetConsoleWindow      = kernel32.NewProc("GetConsoleWindow")
	procGetConsoleProcessList = kernel32.NewProc("GetConsoleProcessList")
	procGetModuleHandleW      = kernel32.NewProc("GetModuleHandleW")

	procShellNotifyIconW = shell32.NewProc("Shell_NotifyIconW")
	procShellExecuteW    = shell32.NewProc("ShellExecuteW")
)

type point struct{ X, Y int32 }

type msgStruct struct {
	Hwnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
}

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   uintptr
	Icon       uintptr
	Cursor     uintptr
	Background uintptr
	MenuName   *uint16
	ClassName  *uint16
	IconSm     uintptr
}

type guid struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

// notifyIconData 对应 NOTIFYICONDATAW（Vista 及之后的布局）。
type notifyIconData struct {
	Size            uint32
	Wnd             uintptr
	ID              uint32
	Flags           uint32
	CallbackMessage uint32
	Icon            uintptr
	Tip             [128]uint16
	State           uint32
	StateMask       uint32
	Info            [256]uint16
	TimeoutVersion  uint32
	InfoTitle       [64]uint16
	InfoFlags       uint32
	GUID            guid
	BalloonIcon     uintptr
}

var (
	window      uintptr
	iconHandle  uintptr
	openURL     string
	quitHandler func()
	consoleHwnd uintptr
)

// Supported 报告当前平台是否支持托盘图标。
func Supported() bool { return true }

// Run 添加托盘图标并进入消息循环，直到用户选择「退出」。必须在主 goroutine 调用。
func Run(opts Options) error {
	// 窗口消息循环要求固定在同一个 OS 线程上。
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	openURL, quitHandler = opts.OpenURL, opts.OnQuit
	consoleHwnd, _, _ = procGetConsoleWindow.Call()

	className := "mdcGoTrayWindow"
	classNamePtr, err := syscall.UTF16PtrFromString(className)
	if err != nil {
		return err
	}
	instance, _, _ := procGetModuleHandleW.Call(0)
	wndClass := wndClassEx{
		Size:      uint32(unsafe.Sizeof(wndClassEx{})),
		WndProc:   syscall.NewCallback(windowProc),
		Instance:  instance,
		ClassName: classNamePtr,
	}
	if atom, _, callErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wndClass))); atom == 0 {
		return fmt.Errorf("托盘：注册窗口类失败（%v）", callErr)
	}
	titlePtr, _ := syscall.UTF16PtrFromString("mdc-go")
	hwnd, _, callErr := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(classNamePtr)), uintptr(unsafe.Pointer(titlePtr)), 0, 0, 0, 0, 0, 0, 0, instance, 0)
	if hwnd == 0 {
		return fmt.Errorf("托盘：创建窗口失败（%v）", callErr)
	}
	window = hwnd

	iconHandle = loadIcon()
	if !notifyIcon(nimAdd, opts.Tooltip) {
		procDestroyWindow.Call(hwnd)
		return fmt.Errorf("托盘：添加图标失败（%s）", notifyIconHint())
	}
	// 图标加成功后再隐藏控制台，失败时还能看到报错。
	// 只有控制台是本进程独占时才隐藏：从 cmd/PowerShell 里启动时那个窗口属于外层
	// shell，藏掉会把用户的终端一起藏掉。
	if !opts.KeepConsole && ownsConsole() {
		hideConsole()
	}

	var message msgStruct
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&message)), 0, 0, 0)
		if ret == 0 || int32(ret) == -1 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&message)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&message)))
	}

	// 窗口存在期间才通知 Shell；进程直接结束时 Windows 会自己清理，这里不依赖它。
	removeIcon()
	return nil
}

// removeIcon 撤掉图标并释放图标句柄，重复调用无害。
func removeIcon() {
	if window != 0 {
		notifyIcon(nimDelete, "")
	}
	if iconHandle != 0 {
		procDestroyIcon.Call(iconHandle)
		iconHandle = 0
	}
}

func windowProc(hwnd uintptr, message uint32, wparam, lparam uintptr) uintptr {
	switch message {
	case trayMessage:
		switch uint32(lparam) {
		case wmLButtonUp:
			openPage()
			return 0
		case wmRButtonUp, wmContextMenu:
			showMenu(hwnd)
			return 0
		}
	case wmCommand:
		switch uint32(wparam & 0xffff) {
		case menuOpen:
			openPage()
			return 0
		case menuConsole:
			toggleConsole()
			return 0
		case menuQuit:
			// 先撤图标再销毁窗口：窗口销毁后再调用 Shell_NotifyIcon 会失败。
			removeIcon()
			if quitHandler != nil {
				quitHandler()
			}
			procDestroyWindow.Call(hwnd)
			return 0
		}
	case wmDestroy:
		procPostQuitMessage.Call(0)
		return 0
	}
	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(message), wparam, lparam)
	return ret
}

func showMenu(hwnd uintptr) {
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer procDestroyMenu.Call(menu)
	appendMenu(menu, menuOpen, "打开管理页面")
	procAppendMenuW.Call(menu, mfSeparator, 0, 0)
	if consoleHwnd != 0 {
		appendMenu(menu, menuConsole, "显示/隐藏控制台")
	}
	appendMenu(menu, menuQuit, "退出")

	var cursor point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&cursor)))
	// 弹出菜单前必须把窗口提到前台，否则点菜单外面时菜单不会消失。
	procSetForegroundWindow.Call(hwnd)
	procTrackPopupMenu.Call(menu, tpmRightButton|tpmLeftAlign, uintptr(uint32(cursor.X)), uintptr(uint32(cursor.Y)), 0, hwnd, 0)
	procPostMessageW.Call(hwnd, wmNull, 0, 0)
}

func appendMenu(menu uintptr, id uintptr, label string) {
	text, err := syscall.UTF16PtrFromString(label)
	if err != nil {
		return
	}
	procAppendMenuW.Call(menu, mfString, id, uintptr(unsafe.Pointer(text)))
}

func openPage() {
	if openURL == "" {
		return
	}
	verb, err := syscall.UTF16PtrFromString("open")
	if err != nil {
		return
	}
	target, err := syscall.UTF16PtrFromString(openURL)
	if err != nil {
		return
	}
	procShellExecuteW.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(target)), 0, 0, swShow)
}

func hideConsole() {
	if consoleHwnd != 0 {
		procShowWindow.Call(consoleHwnd, swHide)
	}
}

// ownsConsole 判断控制台窗口是否为本进程单独创建：双击 exe 时列表里只有自己，
// 从已有终端启动时列表里还会有 cmd/PowerShell 等父进程。
func ownsConsole() bool {
	if consoleHwnd == 0 {
		return false
	}
	var list [4]uint32
	count, _, _ := procGetConsoleProcessList.Call(uintptr(unsafe.Pointer(&list[0])), uintptr(len(list)))
	return count == 1
}

func toggleConsole() {
	if consoleHwnd == 0 {
		return
	}
	// 已隐藏就显示，已显示就隐藏；IsWindowVisible 的返回值是 0/非 0。
	if visible, _, _ := procIsWindowVisible.Call(consoleHwnd); visible != 0 {
		procShowWindow.Call(consoleHwnd, swHide)
	} else {
		procShowWindow.Call(consoleHwnd, swShow)
	}
}

// loadIcon 把内嵌的 ICO 落到临时文件后加载：LoadImage 只接受文件路径或资源句柄。
func loadIcon() uintptr {
	path := filepath.Join(os.TempDir(), "mdc-go-tray.ico")
	if err := os.WriteFile(path, iconBytes, 0o644); err == nil {
		if target, err := syscall.UTF16PtrFromString(path); err == nil {
			if handle, _, _ := procLoadImageW.Call(0, uintptr(unsafe.Pointer(target)), imageIcon, 0, 0, lrLoadFromFile); handle != 0 {
				return handle
			}
		}
	}
	if handle, _, _ := procLoadIconW.Call(0, iconApplication); handle != 0 {
		return handle
	}
	return 0
}

// notifyIconHint 在添加图标失败时补充可能的原因。
func notifyIconHint() string {
	return "通知区域不可用；可用 -tray=false 关闭托盘"
}

func notifyIcon(action uint32, tooltip string) bool {
	var data notifyIconData
	data.Size = uint32(unsafe.Sizeof(data))
	data.Wnd = window
	data.ID = 1
	data.Flags = nifMessage | nifIcon | nifTip
	data.CallbackMessage = trayMessage
	data.Icon = iconHandle
	if tooltip != "" {
		tip, err := syscall.UTF16FromString(tooltip)
		if err == nil {
			// szTip 保留最后一格给结尾的 0。
			if len(tip) > len(data.Tip) {
				tip = tip[:len(data.Tip)]
			}
			copy(data.Tip[:], tip[:len(tip)-1])
		}
	}
	ret, _, _ := procShellNotifyIconW.Call(uintptr(action), uintptr(unsafe.Pointer(&data)))
	return ret != 0
}
