@echo off
cd /d "%~dp0"
if not exist "%~dp0glasslink.exe" go build -o glasslink.exe .
if not exist "%~dp0glasslink-viewer.exe" go build -ldflags "-H windowsgui -s -w" -o glasslink-viewer.exe ./viewer
"%~dp0glasslink.exe" --open
pause
