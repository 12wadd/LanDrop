@echo off
title LanDrop - 防火墙放行 8848
net session >nul 2>&1
if not "%errorlevel%"=="0" (
    echo 需要管理员权限，正在请求提升...
    powershell -NoProfile -Command "Start-Process -FilePath '%~f0' -Verb RunAs" >nul 2>&1
    exit /b
)
set PORT=8848
if not "%~1"=="" set PORT=%~1
echo.
echo 正在为 TCP %PORT% 添加入站放行规则...
netsh advfirewall firewall delete rule name="LanDrop %PORT%" >nul 2>&1
netsh advfirewall firewall add rule name="LanDrop %PORT%" dir=in action=allow protocol=TCP localport=%PORT% profile=any enable=yes
if errorlevel 1 (
    echo [失败] 添加规则失败，可能被安全软件拦截，请改用 wf.msc 手动添加。
) else (
    echo [完成] 已放行 TCP %PORT%（域 ^/ 专用 ^/ 公用 全部生效）。
    echo 手机现在应该能连上了，重新扫码或刷新小程序即可。
)
echo.
pause
