PROJECT := TermctlHost.xcodeproj
SCHEME  := TermctlHost
APP     := build/Build/Products/Release/TermctlHost.app
DMG     := TermctlHost.dmg

.PHONY: generate build run dmg clean

# Regenerate the Xcode project from project.yml (needs `brew install xcodegen`).
generate:
	xcodegen generate

# Release build. The post-build script compiles the Go agent into the bundle,
# so a working Go toolchain must be on PATH.
build: generate
	xcodebuild -project $(PROJECT) -scheme $(SCHEME) \
	  -configuration Release -derivedDataPath build -skipPackagePluginValidation build

# Build and launch the menu-bar app locally.
run: build
	open "$(APP)"

# Wrap the built .app into a drag-to-install disk image — the graphical installer.
dmg: build
	rm -f $(DMG)
	hdiutil create -volname "Termctl Host" -srcfolder "$(APP)" \
	  -ov -format UDZO $(DMG)
	@echo "built $(DMG) — open it and drag Termctl Host to Applications"

clean:
	rm -rf build $(PROJECT) $(DMG)
