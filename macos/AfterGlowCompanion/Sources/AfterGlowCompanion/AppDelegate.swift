import AppKit
import SwiftUI

/// Borderless floating panel for the menu bar companion — eliminates NSPopover's two-tone system arrow seam.
private final class AGFloatingPanel: NSPanel {
    override var canBecomeKey: Bool { true }
    override var canBecomeMain: Bool { false }

    override func cancelOperation(_ sender: Any?) {
        orderOut(nil)
    }
}

@MainActor
final class AppDelegate: NSObject, NSApplicationDelegate, NSWindowDelegate {
    private var statusItem: NSStatusItem!
    private var panel: AGFloatingPanel!
    private var panelState = PopoverPresentationState()
    private var store: CompanionStore!
    private var welcomeWindow: NSWindow?
    private var globalClickMonitor: Any?
    private var localKeyMonitor: Any?

    func applicationDidFinishLaunching(_ notification: Notification) {
        AGTheme.registerBundledFonts()
        NSApp.setActivationPolicy(.accessory)

        store = CompanionStore()
        store.onRequestOpenWelcome = { [weak self] in
            self?.closePanel()
            self?.showWelcomeWindow()
        }

        statusItem = NSStatusBar.system.statusItem(withLength: NSStatusItem.squareLength)
        if let button = statusItem.button {
            button.image = AGMenuBarIcon.makeTemplateImage()
            button.imagePosition = .imageOnly
            button.toolTip = "AfterGlow 伴侣"
            button.action = #selector(togglePanel(_:))
            button.target = self
        }

        buildFloatingPanel()

        if !store.prefs.onboardingCompleted || !store.envConfig.isConfigured {
            showWelcomeWindow()
        } else {
            Task {
                await store.runCompanionCycleOnce(silent: true)
            }
        }
    }

    func applicationShouldHandleReopen(_ sender: NSApplication, hasVisibleWindows flag: Bool) -> Bool {
        if !store.envConfig.isConfigured {
            showWelcomeWindow()
        } else {
            openPanel()
        }
        return true
    }

    func applicationWillTerminate(_ notification: Notification) {
        removeMonitors()
        store?.terminateActiveHelper()
    }

    // MARK: - Seamless Single-Color Floating Menu Bar Panel

    private func buildFloatingPanel() {
        let root = PopoverRootView(store: store, presentation: panelState) { [weak self] in
            self?.closePanel()
        }
        let hosting = NSHostingController(rootView: root)
        hosting.view.wantsLayer = true
        hosting.view.layer?.backgroundColor = NSColor.clear.cgColor

        let p = AGFloatingPanel(
            contentRect: NSRect(x: 0, y: 0, width: PopoverRootView.panelOuterWidth, height: PopoverRootView.panelOuterHeight),
            styleMask: [.borderless, .nonactivatingPanel],
            backing: .buffered,
            defer: false
        )
        p.contentViewController = hosting
        p.isOpaque = false
        p.backgroundColor = .clear
        p.hasShadow = true // Native macOS WindowServer shadow matches exact bubble+arrow alpha without rectangular clipping
        p.level = .statusBar
        p.collectionBehavior = [.canJoinAllSpaces, .fullScreenAuxiliary, .transient]
        p.hidesOnDeactivate = false
        p.isMovable = false
        p.delegate = self
        panel = p
    }

    @objc private func togglePanel(_ sender: AnyObject?) {
        if panel.isVisible {
            closePanel()
        } else {
            openPanel()
        }
    }

    private func openPanel() {
        guard let button = statusItem.button, let buttonWindow = button.window else { return }

        let buttonRectInScreen = buttonWindow.convertToScreen(button.convert(button.bounds, to: nil))
        let screen = buttonWindow.screen
            ?? NSScreen.screens.first(where: { $0.frame.contains(buttonRectInScreen.origin) })
            ?? NSScreen.main
            ?? NSScreen.screens.first

        let panelW = PopoverRootView.panelOuterWidth
        let panelH = PopoverRootView.panelOuterHeight
        let shadowPad = PopoverRootView.shadowMargin
        let bubbleW = PopoverRootView.popoverWidth

        var originX = buttonRectInScreen.midX - panelW / 2.0
        if let visible = screen?.visibleFrame {
            let minX = visible.minX + 6 - shadowPad
            let maxX = visible.maxX - 6 - panelW + shadowPad
            originX = min(max(originX, minX), maxX)
        }
        // Position the arrow tip right beneath the menu bar icon with a crisp 2pt breathing gap
        let originY = buttonRectInScreen.minY - panelH + shadowPad - 2

        // Compute exact arrow X relative to the inner bubble card so it always points straight at the icon
        let bubbleMinX = originX + shadowPad
        let rawArrowX = buttonRectInScreen.midX - bubbleMinX
        let clampedArrowX = min(max(rawArrowX, 28), bubbleW - 28)
        panelState.arrowX = clampedArrowX

        panel.setFrame(NSRect(x: round(originX), y: round(originY), width: panelW, height: panelH), display: true)
        panel.alphaValue = 0
        panel.makeKeyAndOrderFront(nil)
        panel.invalidateShadow()
        NSApp.activate(ignoringOtherApps: true)

        NSAnimationContext.runAnimationGroup { ctx in
            ctx.duration = 0.14
            ctx.timingFunction = CAMediaTimingFunction(name: .easeOut)
            panel.animator().alphaValue = 1
        }

        installDismissMonitors()

        Task { @MainActor in
            await store.reloadLocalConfigAsync(throttlePulseSec: 12)
        }
    }

    private func closePanel() {
        guard panel.isVisible else { return }
        removeMonitors()
        panel.orderOut(nil)
    }

    nonisolated func windowDidResignKey(_ notification: Notification) {
        Task { @MainActor in
            if let win = notification.object as? NSWindow, win === self.panel {
                self.closePanel()
            }
        }
    }

    private func installDismissMonitors() {
        removeMonitors()
        globalClickMonitor = NSEvent.addGlobalMonitorForEvents(matching: [.leftMouseDown, .rightMouseDown]) { [weak self] _ in
            Task { @MainActor in
                self?.closePanel()
            }
        }
        localKeyMonitor = NSEvent.addLocalMonitorForEvents(matching: .keyDown) { [weak self] event in
            if event.keyCode == 53 { // Escape
                self?.closePanel()
                return nil
            }
            return event
        }
    }

    private func removeMonitors() {
        if let m = globalClickMonitor {
            NSEvent.removeMonitor(m)
            globalClickMonitor = nil
        }
        if let m = localKeyMonitor {
            NSEvent.removeMonitor(m)
            localKeyMonitor = nil
        }
    }

    // MARK: - Optically Centered Welcome Window

    private func showWelcomeWindow() {
        Task { @MainActor in
            await store.reloadLocalConfigAsync(throttlePulseSec: 12)
        }
        let winSize = NSSize(width: 500, height: 520)
        if let win = welcomeWindow {
            centerWindowOnActiveScreen(win, size: winSize)
            win.makeKeyAndOrderFront(nil)
            NSApp.activate(ignoringOtherApps: true)
            return
        }
        let hosting = NSHostingController(
            rootView: WelcomeWindowView(store: store) { [weak self] in
                self?.welcomeWindow?.close()
                self?.welcomeWindow = nil
                DispatchQueue.main.asyncAfter(deadline: .now() + 0.14) {
                    self?.openPanel()
                }
            }
        )
        let window = NSWindow(contentViewController: hosting)
        window.title = "AfterGlow 伴侣"
        window.styleMask = [.titled, .closable, .fullSizeContentView]
        window.titlebarAppearsTransparent = true
        window.titleVisibility = .hidden
        window.isMovableByWindowBackground = true
        window.backgroundColor = NSColor(AGTheme.canvas)
        window.isReleasedWhenClosed = false
        window.setContentSize(winSize)
        centerWindowOnActiveScreen(window, size: winSize)
        welcomeWindow = window
        window.makeKeyAndOrderFront(nil)
        NSApp.activate(ignoringOtherApps: true)
    }

    private func centerWindowOnActiveScreen(_ window: NSWindow, size: NSSize) {
        let mouseLoc = NSEvent.mouseLocation
        let targetScreen = NSScreen.screens.first(where: { NSMouseInRect(mouseLoc, $0.frame, false) })
            ?? NSScreen.main
            ?? NSScreen.screens.first
        guard let visible = targetScreen?.visibleFrame else {
            window.center()
            return
        }
        let frameSize = window.frameRect(forContentRect: NSRect(origin: .zero, size: size)).size
        let x = visible.midX - frameSize.width / 2.0
        // Apple HIG optical centering: slightly above geometric vertical center
        let y = visible.midY - frameSize.height / 2.0 + 20.0
        window.setFrame(
            NSRect(x: round(x), y: round(max(visible.minY + 16, y)), width: frameSize.width, height: frameSize.height),
            display: true
        )
    }
}
