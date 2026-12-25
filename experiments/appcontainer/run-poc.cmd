@echo off
setlocal
set "DIST=%~1"
if not defined DIST set "DIST=%~dp0bin\python-dist"
if not exist "%DIST%\python.exe" (
    echo Drag your trusted QWork bin\python-dist folder onto run-poc.cmd
    echo or run run-poc.cmd "C:\path\to\bin\python-dist" from a terminal.
    exit /b 2
)
set "OFFICE="
if /i "%~2"=="office" set "OFFICE=-office"
set "RESULT=0"
echo [1/2] Standard AppContainer control
"%~dp0qwork-appcontainer.exe" -classic -python "%DIST%" %OFFICE%
if errorlevel 1 set "RESULT=1"
echo [2/2] Less Privileged AppContainer
"%~dp0qwork-appcontainer.exe" -python "%DIST%" %OFFICE%
if errorlevel 1 set "RESULT=1"
if "%RESULT%"=="0" (echo Both selected checks passed.) else (echo One or more checks failed. See diagnostics above.)
if not defined CI pause
exit /b %RESULT%
