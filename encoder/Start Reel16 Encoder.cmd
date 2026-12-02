@echo off
cd /d "%~dp0"
if exist "%~dp0node.exe" (
  "%~dp0node.exe" companion.cjs
) else (
  where node.exe >nul 2>&1 || (
    echo Put node.exe beside this launcher or install Node.js 22 or newer.
    pause
    exit /b 1
  )
  node.exe companion.cjs
)
if errorlevel 1 pause
