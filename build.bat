@echo off
cd /d "%~dp0"
go run github.com/akavel/rsrc@v0.10.2 -manifest app.manifest -ico assets/icon.ico -o rsrc.syso
if errorlevel 1 exit /b 1
go build -ldflags "-H windowsgui" -o git-watch-go.exe .
