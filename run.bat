@echo off
setlocal
set "QWORK_PORTABLE=1"
"%~dp0bin\qwork.exe" %*
exit /b %ERRORLEVEL%
