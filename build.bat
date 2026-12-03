@echo off
setlocal

pushd "%~dp0"

if not exist "VERSION" (
    popd
    echo [FAILED] VERSION file not found
    exit /b 1
)

set "APP_VERSION="
for /f "usebackq tokens=1" %%i in ("VERSION") do (
    if not defined APP_VERSION set "APP_VERSION=%%i"
)
if not defined APP_VERSION (
    popd
    echo [FAILED] VERSION file is empty
    exit /b 1
)
if /i not "%APP_VERSION:~0,1%"=="v" if /i not "%APP_VERSION%"=="dev" set "APP_VERSION=v%APP_VERSION%"

set "GIT_COMMIT=unknown"
for /f %%i in ('git rev-parse HEAD 2^>nul') do set "GIT_COMMIT=%%i"

set "BUILD_TIME=unknown"
for /f %%i in ('powershell -NoProfile -Command "[DateTime]::UtcNow | Get-Date -Format yyyy-MM-ddTHH:mm:ssZ"') do set "BUILD_TIME=%%i"

set "LDFLAGS=-s -w -X plumebot/pkg/version.Version=%APP_VERSION% -X plumebot/pkg/version.Commit=%GIT_COMMIT% -X plumebot/pkg/version.BuildTime=%BUILD_TIME%"
set "WIN_OUT=bot_%APP_VERSION%.exe"
set "LINUX_OUT=bot-linux_%APP_VERSION%"

go version
node -v
echo Build version: %APP_VERSION% (commit=%GIT_COMMIT%, built=%BUILD_TIME%)

set CGO_ENABLED=0
set GOARCH=amd64

set WEB_ANS=
set /p WEB_ANS=Build Frontend (builds\web)? [y/n]: 
if /i not "%WEB_ANS%"=="y" goto skip_web

echo === plumebot frontend build ===
pushd web
if not exist node_modules (
    call npm.cmd install
    if errorlevel 1 (
        popd
        popd
        echo [FAILED] npm install
        exit /b 1
    )
)
call npm.cmd run build
if errorlevel 1 (
    popd
    popd
    echo [FAILED] frontend build
    exit /b 1
)
popd

if exist builds\web rmdir /s /q builds\web
mkdir builds\web
xcopy /e /i /y /q web\dist\* builds\web\ >nul
if errorlevel 1 (
    popd
    echo [FAILED] copy builds\web
    exit /b 1
)
echo [OK] builds\web
goto ask_windows

:skip_web
echo [SKIP] builds\web

:ask_windows
set WIN_ANS=
set /p WIN_ANS=Build Windows (builds\%WIN_OUT%)? [y/n]: 
if /i not "%WIN_ANS%"=="y" goto skip_windows

echo === plumebot windows build (%APP_VERSION%) ===
if not exist builds mkdir builds
set GOOS=windows
go build -trimpath -ldflags "%LDFLAGS%" -o "./builds/%WIN_OUT%" ./cmd/bot/
if errorlevel 1 (
    popd
    echo [FAILED] build %WIN_OUT%
    exit /b 1
)
echo [OK] builds\%WIN_OUT%
goto ask_linux

:skip_windows
echo [SKIP] builds\%WIN_OUT%

:ask_linux
set LINUX_ANS=
set /p LINUX_ANS=Build Linux (builds\%LINUX_OUT%)? [y/n]: 
if /i not "%LINUX_ANS%"=="y" goto skip_linux

echo === plumebot linux build (%APP_VERSION%) ===
if not exist builds mkdir builds
set GOOS=linux
go build -trimpath -ldflags "%LDFLAGS%" -o "./builds/%LINUX_OUT%" ./cmd/bot/
if errorlevel 1 (
    popd
    echo [FAILED] build %LINUX_OUT%
    exit /b 1
)
echo [OK] builds\%LINUX_OUT%
goto done

:skip_linux
echo [SKIP] builds\%LINUX_OUT%

:done
popd
endlocal
