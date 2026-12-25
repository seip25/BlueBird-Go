package main

import (
	"crypto/sha1"
	"fmt"
	"html"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

type installerSpec struct {
	Name    string
	Version string
	GOOS    string
	GOARCH  string
	BinPath string
	OutDir  string
}

type installerResult struct {
	StagedPath  string
	PackagePath string
	Note        string
}

// buildDesktopInstaller prepares native installer artifacts inside .bluebird/build/
// and runs native packaging tools (makensis, hdiutil, appimagetool) when installed
// on the host machine.
func buildDesktopInstaller(spec installerSpec) (*installerResult, error) {
	if spec.Name == "" {
		spec.Name = "bluebird-app"
	}
	if spec.Version == "" {
		spec.Version = "1.0.0"
	}
	if spec.OutDir == "" {
		spec.OutDir = "dist"
	}
	if err := os.MkdirAll(spec.OutDir, 0o755); err != nil {
		return nil, err
	}
	switch spec.GOOS {
	case "windows":
		return buildWindowsInstaller(spec)
	case "darwin":
		return buildMacOSInstaller(spec)
	case "linux":
		return buildLinuxInstaller(spec)
	default:
		return nil, fmt.Errorf("installers are supported for windows, darwin, and linux (got %s)", spec.GOOS)
	}
}

func buildWindowsInstaller(spec installerSpec) (*installerResult, error) {
	stageDir := filepath.Join(".bluebird", "build", fmt.Sprintf("windows-%s", spec.GOARCH))
	if err := os.MkdirAll(stageDir, 0o755); err != nil {
		return nil, err
	}
	exeName := spec.Name + ".exe"
	stagedBin := filepath.Join(stageDir, exeName)
	if err := copyInstallerFile(spec.BinPath, stagedBin, 0o755); err != nil {
		return nil, err
	}

	absOut, _ := filepath.Abs(filepath.Join(spec.OutDir, fmt.Sprintf("%s-%s-setup-%s.exe", spec.Name, spec.Version, spec.GOARCH)))
	nsiPath := filepath.Join(stageDir, spec.Name+".nsi")
	nsi := fmt.Sprintf(`Unicode true
!include "MUI2.nsh"
!define APP_NAME "%s"
!define APP_VERSION "%s"
!define UNINSTALL_KEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\%s"
Name "%s"
OutFile "%s"
InstallDir "$LOCALAPPDATA\%s"
RequestExecutionLevel user
!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_LANGUAGE "Spanish"
!insertmacro MUI_LANGUAGE "English"

Section "Install"
  SetOutPath "$INSTDIR"
  File "%s"
  CreateDirectory "$SMPROGRAMS\%s"
  CreateShortcut "$SMPROGRAMS\%s\%s.lnk" "$INSTDIR\%s"
  CreateShortcut "$DESKTOP\%s.lnk" "$INSTDIR\%s"
  WriteUninstaller "$INSTDIR\Uninstall.exe"
  ; "Add or remove programs"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "DisplayName" "${APP_NAME}"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "DisplayVersion" "${APP_VERSION}"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "Publisher" "${APP_NAME}"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "UninstallString" '"$INSTDIR\Uninstall.exe"'
  WriteRegDWORD HKCU "${UNINSTALL_KEY}" "NoModify" 1
  WriteRegDWORD HKCU "${UNINSTALL_KEY}" "NoRepair" 1
SectionEnd

Section "Uninstall"
  Delete "$DESKTOP\%s.lnk"
  Delete "$SMPROGRAMS\%s\%s.lnk"
  RMDir "$SMPROGRAMS\%s"
  Delete "$INSTDIR\%s"
  Delete "$INSTDIR\Uninstall.exe"
  RMDir "$INSTDIR"
  DeleteRegKey HKCU "${UNINSTALL_KEY}"
SectionEnd
`, spec.Name, spec.Version, spec.Name, spec.Name, absOut, spec.Name, exeName,
		spec.Name, spec.Name, spec.Name, exeName,
		spec.Name, exeName,
		spec.Name, spec.Name, spec.Name, spec.Name, exeName)

	if err := os.WriteFile(nsiPath, []byte(nsi), 0o644); err != nil {
		return nil, err
	}

	wxsPath := filepath.Join(stageDir, spec.Name+".wxs")
	wxs := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<Wix xmlns="http://wixtoolset.org/schemas/v4/wxs">
  <Package Name="%s" Manufacturer="%s" Version="%s" UpgradeCode="%s" Scope="perUser">
    <MajorUpgrade DowngradeErrorMessage="A newer version is already installed." />
    <MediaTemplate EmbedCab="yes" />
    <StandardDirectory Id="LocalAppDataFolder">
      <Directory Id="INSTALLFOLDER" Name="%s">
        <Component Id="MainExe" Guid="*">
          <File Source="%s" KeyPath="yes" />
        </Component>
      </Directory>
    </StandardDirectory>
  </Package>
</Wix>
`, html.EscapeString(spec.Name), html.EscapeString(spec.Name), normalizeMSIversion(spec.Version), upgradeCode(spec.Name), html.EscapeString(spec.Name), html.EscapeString(exeName))
	if err := os.WriteFile(wxsPath, []byte(wxs), 0o644); err != nil {
		return nil, err
	}

	if makensis, err := exec.LookPath("makensis"); err == nil {
		cmd := exec.Command(makensis, nsiPath)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			return nil, fmt.Errorf("makensis failed: %w", err)
		}
		return &installerResult{StagedPath: stageDir, PackagePath: absOut}, nil
	}
	return &installerResult{
		StagedPath: nsiPath,
		Note:       "NSIS (.nsi) & WiX (.wxs) scripts generated; install NSIS (makensis) or WiX to compile the final .exe/.msi",
	}, nil
}

func buildMacOSInstaller(spec installerSpec) (*installerResult, error) {
	appTitle := strings.ToUpper(spec.Name[:1]) + spec.Name[1:]
	stageDir := filepath.Join(".bluebird", "build", fmt.Sprintf("darwin-%s", spec.GOARCH))
	appBundle := filepath.Join(stageDir, appTitle+".app")
	macOSDir := filepath.Join(appBundle, "Contents", "MacOS")
	if err := os.MkdirAll(macOSDir, 0o755); err != nil {
		return nil, err
	}
	if err := copyInstallerFile(spec.BinPath, filepath.Join(macOSDir, spec.Name), 0o755); err != nil {
		return nil, err
	}

	plist := fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>CFBundleName</key>
  <string>%s</string>
  <key>CFBundleDisplayName</key>
  <string>%s</string>
  <key>CFBundleIdentifier</key>
  <string>com.bluebird.%s</string>
  <key>CFBundleVersion</key>
  <string>%s</string>
  <key>CFBundleShortVersionString</key>
  <string>%s</string>
  <key>CFBundleExecutable</key>
  <string>%s</string>
  <key>CFBundlePackageType</key>
  <string>APPL</string>
  <key>NSHighResolutionCapable</key>
  <true/>
</dict>
</plist>
`, html.EscapeString(appTitle), html.EscapeString(appTitle), bundleID(spec.Name), html.EscapeString(spec.Version), html.EscapeString(spec.Version), html.EscapeString(spec.Name))
	if err := os.WriteFile(filepath.Join(appBundle, "Contents", "Info.plist"), []byte(plist), 0o644); err != nil {
		return nil, err
	}

	dmgPath := filepath.Join(spec.OutDir, fmt.Sprintf("%s-%s-%s.dmg", spec.Name, spec.Version, spec.GOARCH))
	if runtime.GOOS == "darwin" {
		if hdiutil, err := exec.LookPath("hdiutil"); err == nil {
			_ = os.Remove(dmgPath)
			cmd := exec.Command(hdiutil, "create", "-volname", appTitle, "-srcfolder", appBundle, "-ov", "-format", "UDZO", dmgPath)
			cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
			if err := cmd.Run(); err != nil {
				return nil, fmt.Errorf("hdiutil failed: %w", err)
			}
			return &installerResult{StagedPath: appBundle, PackagePath: dmgPath}, nil
		}
	}
	return &installerResult{
		StagedPath: appBundle,
		Note:       ".app bundle generated; run on macOS with hdiutil to produce .dmg",
	}, nil
}

func buildLinuxInstaller(spec installerSpec) (*installerResult, error) {
	appTitle := strings.ToUpper(spec.Name[:1]) + spec.Name[1:]
	stageDir := filepath.Join(".bluebird", "build", fmt.Sprintf("linux-%s", spec.GOARCH))
	appDir := filepath.Join(stageDir, appTitle+".AppDir")
	binDir := filepath.Join(appDir, "usr", "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return nil, err
	}
	if err := copyInstallerFile(spec.BinPath, filepath.Join(binDir, spec.Name), 0o755); err != nil {
		return nil, err
	}

	appRun := fmt.Sprintf("#!/bin/sh\nHERE=\"$(dirname \"$(readlink -f \"$0\")\")\"\nexec \"$HERE/usr/bin/%s\" \"$@\"\n", spec.Name)
	if err := os.WriteFile(filepath.Join(appDir, "AppRun"), []byte(appRun), 0o755); err != nil {
		return nil, err
	}
	desktopEntry := fmt.Sprintf(`[Desktop Entry]
Type=Application
Name=%s
Exec=%s
Icon=%s
Categories=Utility;
Terminal=false
`, appTitle, spec.Name, spec.Name)
	if err := os.WriteFile(filepath.Join(appDir, spec.Name+".desktop"), []byte(desktopEntry), 0o644); err != nil {
		return nil, err
	}
	// Minimal SVG icon so appimagetool always finds a matching icon asset.
	iconSVG := `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 64 64"><rect width="64" height="64" rx="14" fill="#18181b"/><circle cx="32" cy="32" r="14" fill="#fafafa"/></svg>`
	if err := os.WriteFile(filepath.Join(appDir, spec.Name+".svg"), []byte(iconSVG), 0o644); err != nil {
		return nil, err
	}

	outAppImage := filepath.Join(spec.OutDir, fmt.Sprintf("%s-%s-%s.AppImage", spec.Name, spec.Version, spec.GOARCH))
	if tool, err := exec.LookPath("appimagetool"); err == nil && runtime.GOOS == "linux" {
		cmd := exec.Command(tool, appDir, outAppImage)
		if arch := appImageArch[spec.GOARCH]; arch != "" { // it cannot guess the one of a cross build
			cmd.Env = append(os.Environ(), "ARCH="+arch)
		}
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Run(); err != nil {
			return nil, fmt.Errorf("appimagetool failed: %w", err)
		}
		return &installerResult{StagedPath: appDir, PackagePath: outAppImage}, nil
	}
	return &installerResult{
		StagedPath: appDir,
		Note:       "AppDir staged; install appimagetool on Linux to pack .AppImage",
	}, nil
}

func copyInstallerFile(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

var appImageArch = map[string]string{"amd64": "x86_64", "arm64": "aarch64", "arm": "armhf", "386": "i686"}

// upgradeCode identifies the application for Windows Installer: the same for
// every version of it and different for each application (UUID v5 of the name).
// With a shared code, installing one application would remove the others.
func upgradeCode(name string) string {
	sum := sha1.Sum([]byte("bluebird-go/desktop/" + name))
	b := sum[:16]
	b[6] = b[6]&0x0f | 0x50
	b[8] = b[8]&0x3f | 0x80
	return strings.ToUpper(fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:]))
}

// bundleID is the CFBundleIdentifier, which allows letters, digits, "-" and ".".
func bundleID(name string) string {
	return "com.bluebird." + strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '.' {
			return r
		}
		return '-'
	}, strings.ToLower(name))
}

func normalizeMSIversion(v string) string {
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	parts := append(strings.Split(v, "."), "0", "0")[:3]
	for i, p := range parts {
		if _, err := strconv.ParseUint(p, 10, 16); err != nil {
			parts[i] = "0"
		}
	}
	return strings.Join(parts, ".")
}
