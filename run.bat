@echo off
rem qwork portable launcher — Windows (cmd)
rem
rem Purpose: put .\bin first on PATH so qwork and its shell tool
rem prefer the tools carried with the directory (e.g. .\bin\python.exe),
rem useful on machines without a dev environment.
rem
rem Plus: on first launch, download standalone python3 into .\bin\python-dist
rem (with local pip, installs stay inside the directory, system python untouched).
rem Already there? Skip the download.
rem
rem Constitution: docs\constitution.md Art.1, Art.2, Art.5
rem   - whole directory is portable, data follows cwd, not binary location
rem   - this script only fixes PATH + launches, it does NOT change workdir
rem   - download is an explicit exception: writes to <workdir>\bin only,
rem     never to system paths. QWORK_NO_PYTHON=1 disables it,
rem     QWORK_PYTHON_URL overrides the mirror.
rem
rem Usage:
rem   run.bat "hello qwork"
rem   run.bat -provider ollama -model llama3.1 "hi"
rem   run.bat --version
rem   run.bat update          Install the latest official qwork (no Python needed).
rem   run.bat serve            Serve the web UI (auto-opens the browser;
rem                             QWORK_NO_BROWSER=1 disables the pop-up).
rem   run.bat                   No prompt on a terminal = serve (same as above).
rem
rem Layout:
rem   <workdir>\
rem     run.bat             <- this file
rem     run.sh              <- Linux/macOS version
rem     bin\qwork.exe       <- main binary
rem     bin\python-dist\    <- auto-downloaded standalone python (with pip)
rem     bin\python.exe      <- yours also works if you pre-place it (legacy)
rem     qwork.toml          <- config, follows the directory
rem     .qwork\             <- runtime output
rem
rem Env:
rem   QWORK_NO_PYTHON=1          disable auto-download (CI / use system python)
rem   QWORK_NO_BROWSER=1         serve without auto-opening the browser
rem   QWORK_PYTHON_VERSION=3.12.16   which cpython (default 3.12.16)
rem   QWORK_PYTHON_RELEASE=20261208 release tag of python-build-standalone
rem   QWORK_PYTHON_URL=https://...  full tarball URL override (intranet mirror)

setlocal
set "SCRIPT_DIR=%~dp0"
set "BIN_DIR=%SCRIPT_DIR%bin"
set "PYDIR=%BIN_DIR%\python-dist"
set "PYEXE=%PYDIR%\python.exe"

rem Maintenance never downloads Python or opens the workdir.
if "%~1"=="update" goto :update

if not defined QWORK_PYTHON_VERSION set "QWORK_PYTHON_VERSION=3.12.16"
if not defined QWORK_PYTHON_RELEASE set "QWORK_PYTHON_RELEASE=20261208"

if not exist "%BIN_DIR%\" mkdir "%BIN_DIR%" 2>nul

rem Keep system python clean: ignore %APPDATA%\Python / user site.
set "PYTHONNOUSERSITE=1"
set "PIP_DISABLE_PIP_VERSION_CHECK=1"
rem Force Python UTF-8 mode so Chinese prints correctly on zh-TW Windows (default cp950).
set "PYTHONUTF8=1"
set "PYTHONIOENCODING=utf-8"

rem 1) python-dist already there -> use it. 2) legacy pre-placed one -> respect it.
if exist "%PYEXE%" goto :python_ready
if exist "%BIN_DIR%\python.exe" goto :python_ready
if "%QWORK_NO_PYTHON%"=="1" goto :python_ready

rem --- detect arch triple ---
set "PYTRIPLE="
if /i "%PROCESSOR_ARCHITECTURE%"=="AMD64" set "PYTRIPLE=x86_64-pc-windows-msvc"
if /i "%PROCESSOR_ARCHITECTURE%"=="ARM64" set "PYTRIPLE=aarch64-pc-windows-msvc"
if defined PROCESSOR_ARCHITEW6432 (
  if /i "%PROCESSOR_ARCHITEW6432%"=="AMD64" set "PYTRIPLE=x86_64-pc-windows-msvc"
  if /i "%PROCESSOR_ARCHITEW6432%"=="ARM64" set "PYTRIPLE=aarch64-pc-windows-msvc"
)
if not defined PYTRIPLE (
  echo [qwork] unsupported arch: PROCESSOR_ARCHITECTURE=%PROCESSOR_ARCHITECTURE% 1>&2
  echo [qwork] set QWORK_PYTHON_URL to a matching python-build-standalone tarball, or QWORK_NO_PYTHON=1 1>&2
  exit /b 1
)

if not defined QWORK_PYTHON_URL (
  set "QWORK_PYTHON_URL=https://github.com/astral-sh/python-build-standalone/releases/download/%QWORK_PYTHON_RELEASE%/cpython-%QWORK_PYTHON_VERSION%+%QWORK_PYTHON_RELEASE%-%PYTRIPLE%-install_only.tar.gz"
)

set "PYTGZ=%TEMP%\qwork-python-%RANDOM%.tgz"
set "PYTMP=%TEMP%\qwork-python-%RANDOM%-ex"

echo [qwork] portable python not found, downloading to %PYDIR% ... 1>&2
echo [qwork]   %QWORK_PYTHON_URL% 1>&2

if not exist "%PYDIR%\" mkdir "%PYDIR%" 2>nul
if not exist "%PYTMP%\" mkdir "%PYTMP%" 2>nul

where curl.exe >nul 2>nul
if %ERRORLEVEL%==0 (
  curl.exe -fsSL -o "%PYTGZ%" "%QWORK_PYTHON_URL%"
  if errorlevel 1 goto :dl_fail
) else (
  powershell -NoProfile -Command "Invoke-WebRequest -Uri $env:QWORK_PYTHON_URL -OutFile $env:PYTGZ"
  if errorlevel 1 goto :dl_fail
)

where tar.exe >nul 2>nul
if errorlevel 1 (
  echo [qwork] need tar.exe to unpack portable python ^(Win10 1803+ has it^) 1>&2
  echo [qwork] or pre-place python at %BIN_DIR%\python.exe, or set QWORK_NO_PYTHON=1 1>&2
  exit /b 1
)
rem tarball top level is python\..., strip it into python-dist.
tar -xzf "%PYTGZ%" -C "%PYDIR%" --strip-components=1
if errorlevel 1 (
  echo [qwork] extract failed: %PYTGZ% 1>&2
  exit /b 1
)
del /q "%PYTGZ%" 2>nul
rmdir /s /q "%PYTMP%" 2>nul
echo %QWORK_PYTHON_VERSION%+%QWORK_PYTHON_RELEASE%>"%PYDIR%\.qwork-python-version"

if not exist "%PYEXE%" (
  echo [qwork] portable python install broken: %PYEXE% missing 1>&2
  exit /b 1
)
"%PYEXE%" --version
"%PYEXE%" -m pip --version
if errorlevel 1 (
  echo [qwork] portable pip check failed 1>&2
  exit /b 1
)
echo [qwork] portable python ready: %PYEXE% ^(pip installs stay inside %PYDIR%, system python untouched^) 1>&2
goto :python_ready

:dl_fail
echo [qwork] download failed: %QWORK_PYTHON_URL% 1>&2
echo [qwork] offline? pre-place python at %BIN_DIR%\python.exe, or set QWORK_NO_PYTHON=1 / QWORK_PYTHON_URL=^<mirror^> 1>&2
exit /b 1

:python_ready
rem Prepend .\bin + python-dist so qwork's shell tool finds them first.
rem python-dist\Scripts is empty today (pip via python -m pip) but kept for future pip --target scripts.
set "PATH=%BIN_DIR%;%PYDIR%;%PYDIR%\Scripts;%PATH%"

if exist "%BIN_DIR%\qwork.exe" (
  "%BIN_DIR%\qwork.exe" %*
) else (
  echo [qwork] missing %BIN_DIR%\qwork.exe ^(did you build? try: go build -o ./bin/qwork.exe ./cmd/qwork^) 1>&2
  exit /b 1
)

exit /b %ERRORLEVEL%

:update
"%BIN_DIR%\qwork.exe" %*
exit /b %ERRORLEVEL%
