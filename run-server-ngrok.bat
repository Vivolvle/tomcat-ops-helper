@echo off
start "Tomcat Ops Helper - ngrok" powershell.exe -NoLogo -NoProfile -ExecutionPolicy Bypass -File "%~dp0run-server-ngrok.ps1"
