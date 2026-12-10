@echo off
rem qwork portable launcher — Windows (cmd)
rem
rem Purpose: put .\bin first on PATH so qwork and its shell tool
rem prefer the tools carried with the directory (e.g. .\bin\python.exe),
rem useful on machines without a dev environment.
rem
rem Constitution: docs\constitution.md Art.1, Art.2
rem   - whole directory is portable, data follows cwd, not binary location
rem   - this script only fixes PATH + launches, it does NOT change workdir
rem
rem Usage:
rem   run.bat "hello qwork"
rem   run.bat -provider ollama -model llama3.1 "hi"
rem   run.bat --version
rem
rem Layout:
rem   <workdir>\
rem     run.bat             ^<- this file
rem     run.sh              ^<- Linux/macOS version
rem     bin\qwork.exe       ^<- main binary
rem     bin\python.exe      ^<- portable tool you carry (optional)
rem     qwork.toml          ^<- config, follows the directory
rem     .qwork\             ^<- runtime output

setlocal
set "SCRIPT_DIR=%~dp0"
set "BIN_DIR=%SCRIPT_DIR%bin"

if not exist "%BIN_DIR%\" (
  echo [qwork] missing bin dir: %BIN_DIR% 1>&2
  exit /b 1
)

rem Prepend .\bin to PATH for this process and children (qwork shell tool inherits it).
set "PATH=%BIN_DIR%;%PATH%"

if exist "%BIN_DIR%\qwork.exe" (
  "%BIN_DIR%\qwork.exe" %*
) else (
  echo [qwork] missing %BIN_DIR%\qwork.exe ^(did you build? try: go build -o ./bin/qwork.exe ./cmd/qwork^) 1>&2
  exit /b 1
)
