@echo off
REM Builds the Tauri control center shell and drops it next to the Go binary.
setlocal

call "C:\Program Files\Microsoft Visual Studio\2022\Community\VC\Auxiliary\Build\vcvars64.bat" >nul 2>&1

cd /d "%~dp0"
node prepare-ui.mjs
if errorlevel 1 exit /b 1
call npx.cmd tauri build --no-bundle
if errorlevel 1 exit /b 1

REM The Go tray looks for the shell next to its own executable.
copy /Y "src-tauri\_target\release\stand-reminder-desktop.exe" "..\stand-reminder-desktop.exe" >nul
if errorlevel 1 (
  echo Failed to copy the control center shell.
  exit /b 1
)

echo Control center shell built: ..\stand-reminder-desktop.exe
