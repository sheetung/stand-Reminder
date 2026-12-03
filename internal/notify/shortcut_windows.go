//go:build windows

package notify

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const shortcutTimeout = 30 * time.Second

var shortcutMu sync.Mutex

func resolveNotificationTarget() (string, error) {
	exePath, err := os.Executable()
	if err != nil {
		return "", err
	}
	if strings.Contains(strings.ToLower(exePath), "go-build") {
		cwd, err := os.Getwd()
		if err == nil {
			candidate := filepath.Join(cwd, "stand-reminder.exe")
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
				return candidate, nil
			}
		}
	}
	return exePath, nil
}

// Windows only associates unpackaged Toast notifications with a Start Menu
// shortcut carrying the application's AppUserModelID. Portable builds need the
// same registration as the installed version, not merely a call to Show().
func (n *WindowsNotifier) ensureShortcut() error {
	exePath, err := resolveNotificationTarget()
	if err != nil {
		return err
	}
	shortcutPath := filepath.Join(os.Getenv("APPDATA"), "Microsoft", "Windows", "Start Menu", "Programs", "Stand Reminder.lnk")
	// Serialize creation for the startup and test notifications, but do not
	// make the rest of the notification code depend on mutable shared state.
	shortcutMu.Lock()
	defer shortcutMu.Unlock()
	// The Start Menu shortcut must carry our AppUserModelID and point at the
	// current binary. Recreate it during startup if a portable build has moved;
	// notification-time creation remains a fallback for a deleted shortcut.
	if targetMatchesShortcut(shortcutPath, exePath) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(shortcutPath), 0o755); err != nil {
		return err
	}

	script := strings.TrimSpace(`
$ErrorActionPreference = 'Stop'
Add-Type -Language CSharp @"
using System;
using System.Runtime.InteropServices;
using System.Runtime.InteropServices.ComTypes;
[ComImport, Guid("00021401-0000-0000-C000-000000000046")]
internal class CShellLink {}
[ComImport, InterfaceType(ComInterfaceType.InterfaceIsIUnknown), Guid("000214F9-0000-0000-C000-000000000046")]
internal interface IShellLinkW {
    void GetPath([Out, MarshalAs(UnmanagedType.LPWStr)] System.Text.StringBuilder file, int maxPath, IntPtr findData, uint flags);
    void GetIDList(out IntPtr idList);
    void SetIDList(IntPtr idList);
    void GetDescription([Out, MarshalAs(UnmanagedType.LPWStr)] System.Text.StringBuilder name, int maxName);
    void SetDescription([MarshalAs(UnmanagedType.LPWStr)] string name);
    void GetWorkingDirectory([Out, MarshalAs(UnmanagedType.LPWStr)] System.Text.StringBuilder dir, int maxPath);
    void SetWorkingDirectory([MarshalAs(UnmanagedType.LPWStr)] string dir);
    void GetArguments([Out, MarshalAs(UnmanagedType.LPWStr)] System.Text.StringBuilder args, int maxPath);
    void SetArguments([MarshalAs(UnmanagedType.LPWStr)] string args);
    void GetHotkey(out short hotkey);
    void SetHotkey(short hotkey);
    void GetShowCmd(out int showCmd);
    void SetShowCmd(int showCmd);
    void GetIconLocation([Out, MarshalAs(UnmanagedType.LPWStr)] System.Text.StringBuilder iconPath, int iconPathLength, out int iconIndex);
    void SetIconLocation([MarshalAs(UnmanagedType.LPWStr)] string iconPath, int iconIndex);
    void SetRelativePath([MarshalAs(UnmanagedType.LPWStr)] string relativePath, uint reserved);
    void Resolve(IntPtr hwnd, uint flags);
    void SetPath([MarshalAs(UnmanagedType.LPWStr)] string file);
}
[ComImport, InterfaceType(ComInterfaceType.InterfaceIsIUnknown), Guid("886D8EEB-8CF2-4446-8D02-CDBA1DBDCF99")]
internal interface IPropertyStore {
    void GetCount(out uint count);
    void GetAt(uint index, out PROPERTYKEY key);
    void GetValue(ref PROPERTYKEY key, out PROPVARIANT value);
    void SetValue(ref PROPERTYKEY key, ref PROPVARIANT value);
    void Commit();
}
[StructLayout(LayoutKind.Sequential, Pack = 4)]
internal struct PROPERTYKEY {
    public Guid fmtid;
    public uint pid;
    public PROPERTYKEY(Guid guid, uint id) { fmtid = guid; pid = id; }
}
[StructLayout(LayoutKind.Sequential)]
internal struct PROPVARIANT {
    public ushort vt;
    public ushort reserved1, reserved2, reserved3;
    public IntPtr pointer;
    public int padding;
}
public static class StandReminderShortcut {
    public static void Create(string shortcutPath, string targetPath, string appId) {
        var link = (IShellLinkW)new CShellLink();
        link.SetPath(targetPath);
        link.SetWorkingDirectory(System.IO.Path.GetDirectoryName(targetPath));
        link.SetDescription("Stand Reminder notifications");
        link.SetIconLocation(targetPath, 0);
        var store = (IPropertyStore)link;
        var key = new PROPERTYKEY(new Guid("9F4C2855-9F79-4B39-A8D0-E1D42DE1D5F3"), 5);
        var value = new PROPVARIANT { vt = 31, pointer = Marshal.StringToCoTaskMemUni(appId) };
        try { store.SetValue(ref key, ref value); store.Commit(); }
        finally { Marshal.FreeCoTaskMem(value.pointer); }
        ((IPersistFile)link).Save(shortcutPath, true);
    }
}
"@
[StandReminderShortcut]::Create($env:STAND_SHORTCUT_PATH, $env:STAND_TARGET_PATH, $env:STAND_APP_ID)
`)
	return runPowerShellWithTimeout(script, map[string]string{
		"STAND_SHORTCUT_PATH": shortcutPath,
		"STAND_TARGET_PATH":   exePath,
		"STAND_APP_ID":        appID,
	}, shortcutTimeout)
}

func targetMatchesShortcut(shortcutPath, targetPath string) bool {
	if _, err := os.Stat(shortcutPath); err != nil {
		return false
	}
	script := strings.TrimSpace(`
$link = (New-Object -ComObject WScript.Shell).CreateShortcut($env:STAND_SHORTCUT_PATH)
[Environment]::Exit($(if ($link.TargetPath -ieq $env:STAND_TARGET_PATH) { 0 } else { 1 }))
`)
	return runPowerShellWithTimeout(script, map[string]string{
		"STAND_SHORTCUT_PATH": shortcutPath,
		"STAND_TARGET_PATH":   targetPath,
	}, shortcutTimeout) == nil
}
