// ONVIF.app is a native macOS window around tools/ui.
//
// It starts the bundled onvif-ui binary on a loopback address, waits for the
// port to accept, and shows the page in a WKWebView. Quitting stops the child
// with SIGTERM. If the address is already taken, the window shows whatever is
// listening there and nothing is started or stopped. The app never hands a URL
// to a browser.

import AppKit
import Darwin
import WebKit

let defaultAddr = "127.0.0.1:8787"

/// Address parses "-addr 127.0.0.1:PORT" from the command line. Only the IPv4
/// loopback host is accepted; anything else falls back to the default.
struct Address {
    let host = "127.0.0.1"
    let port: UInt16

    var text: String { "\(host):\(port)" }
    var url: URL { URL(string: "http://\(host):\(port)/")! }

    static func fromArguments(_ args: [String]) -> Address {
        var value = defaultAddr
        if let i = args.firstIndex(of: "-addr"), i + 1 < args.count {
            value = args[i + 1]
        }
        let parts = value.split(separator: ":", omittingEmptySubsequences: false)
        if parts.count == 2, parts[0] == "127.0.0.1", let p = UInt16(parts[1]), p != 0 {
            return Address(port: p)
        }
        return Address(port: 8787)
    }

    /// accepts reports whether a TCP connect to the address succeeds.
    func accepts() -> Bool {
        let fd = socket(AF_INET, SOCK_STREAM, 0)
        if fd < 0 { return false }
        defer { close(fd) }
        var sa = sockaddr_in()
        sa.sin_len = UInt8(MemoryLayout<sockaddr_in>.size)
        sa.sin_family = sa_family_t(AF_INET)
        sa.sin_port = port.bigEndian
        sa.sin_addr.s_addr = inet_addr(host)
        let rc = withUnsafePointer(to: &sa) {
            $0.withMemoryRebound(to: sockaddr.self, capacity: 1) {
                connect(fd, $0, socklen_t(MemoryLayout<sockaddr_in>.size))
            }
        }
        return rc == 0
    }
}

/// WindowSize picks the launch frame: the screen's visible frame (menu bar
/// and Dock excluded) inset by a margin. The window stays resizable and is
/// never put in full-screen mode.
enum WindowSize {
    static let autosaveName = "ONVIFMainWindow"
    static let margin: CGFloat = 24
    /// A saved frame is kept when it covers at least this share of the
    /// large frame in both directions.
    static let keepShare: CGFloat = 0.75
    /// The page grows a document scrollbar below this content height.
    static let pageMinHeight: CGFloat = 700
    /// The size every earlier version opened at. It is always replaced.
    static let oldSize = NSSize(width: 1280, height: 820)

    static func large(in visible: NSRect) -> NSRect {
        let r = visible.insetBy(dx: margin, dy: margin)
        if r.width < 640 || r.height < 420 {
            return visible
        }
        return r.integral
    }

    static func keeps(_ frame: NSRect, contentHeight: CGFloat, in visible: NSRect) -> Bool {
        let want = large(in: visible)
        if frame.size == oldSize { return false }
        if contentHeight < pageMinHeight && want.height - (frame.height - contentHeight) >= pageMinHeight {
            return false
        }
        guard visible.contains(frame.insetBy(dx: 1, dy: 1)) else { return false }
        return frame.width >= want.width * keepShare && frame.height >= want.height * keepShare
    }
}

/// Theme maps the page's theme choice to the window appearance. System
/// leaves the appearance to macOS; Light and Dark fix it. The last choice is
/// kept in the app's defaults so the window opens in it before the page loads.
enum Theme {
    static let defaultsKey = "ONVIFTheme"
    static let messageName = "onvifTheme"

    static func appearance(for choice: String) -> NSAppearance? {
        switch choice {
        case "light": return NSAppearance(named: .aqua)
        case "dark": return NSAppearance(named: .darkAqua)
        default: return nil
        }
    }

    static func apply(_ choice: String) {
        let known = ["system", "light", "dark"].contains(choice) ? choice : "system"
        NSApp.appearance = appearance(for: known)
        UserDefaults.standard.set(known, forKey: defaultsKey)
    }

    static func restore() {
        apply(UserDefaults.standard.string(forKey: defaultsKey) ?? "system")
    }
}

/// ThemeMessages receives the page's theme choice. It holds the delegate
/// weakly because the content controller keeps its handlers alive.
final class ThemeMessages: NSObject, WKScriptMessageHandler {
    weak var delegate: AppDelegate?

    init(_ delegate: AppDelegate) { self.delegate = delegate }

    func userContentController(_ controller: WKUserContentController, didReceive message: WKScriptMessage) {
        guard let d = delegate, let choice = message.body as? String else { return }
        // Only the local page may change the window.
        let origin = message.frameInfo.securityOrigin
        guard origin.host == d.addr.host, origin.port == Int(d.addr.port) else { return }
        Theme.apply(choice)
    }
}

final class AppDelegate: NSObject, NSApplicationDelegate, WKNavigationDelegate, WKUIDelegate {
    let addr = Address.fromArguments(CommandLine.arguments)
    var window: NSWindow!
    var web: WKWebView!
    var child: Process?
    var signalSources: [DispatchSourceSignal] = []

    func applicationDidFinishLaunching(_ note: Notification) {
        buildMenu()
        Theme.restore()
        buildWindow()
        handleSignals()
        NSApp.activate(ignoringOtherApps: true)

        if addr.accepts() {
            // Something already serves this address. Show it and leave it alone.
            load()
            return
        }
        do {
            try startChild()
        } catch {
            showError("Could not start onvif-ui: \(error.localizedDescription)")
            return
        }
        waitForPort(deadline: Date().addingTimeInterval(20))
    }

    func applicationShouldTerminateAfterLastWindowClosed(_ app: NSApplication) -> Bool {
        true
    }

    func applicationWillTerminate(_ note: Notification) {
        stopChild()
    }

    // MARK: child process

    func startChild() throws {
        guard let bin = Bundle.main.url(forAuxiliaryExecutable: "onvif-ui") else {
            throw NSError(domain: "ONVIF", code: 1, userInfo: [
                NSLocalizedDescriptionKey: "onvif-ui is missing from the app bundle.",
            ])
        }
        let p = Process()
        p.executableURL = bin
        p.arguments = ["-addr", addr.text]
        p.standardInput = FileHandle.nullDevice
        p.standardOutput = FileHandle.nullDevice
        p.terminationHandler = { [weak self] proc in
            DispatchQueue.main.async { self?.childExited(proc) }
        }
        try p.run()
        child = p
    }

    func childExited(_ proc: Process) {
        guard child === proc else { return }
        child = nil
        if addr.accepts() {
            // Another program took the address first; it is still serving.
            return
        }
        showError("onvif-ui stopped (exit status \(proc.terminationStatus)).")
    }

    /// stopChild sends SIGTERM and waits a few seconds so onvif-ui can
    /// unsubscribe its event pull point. It only touches the process it started.
    func stopChild() {
        guard let p = child, p.isRunning else { return }
        child = nil
        p.terminationHandler = nil
        p.terminate()
        let deadline = Date().addingTimeInterval(6)
        while p.isRunning && Date() < deadline {
            usleep(50_000)
        }
        if p.isRunning {
            kill(p.processIdentifier, SIGKILL)
        }
    }

    func handleSignals() {
        for sig in [SIGTERM, SIGINT, SIGHUP] {
            signal(sig, SIG_IGN)
            let src = DispatchSource.makeSignalSource(signal: sig, queue: .main)
            src.setEventHandler { NSApp.terminate(nil) }
            src.resume()
            signalSources.append(src)
        }
    }

    func waitForPort(deadline: Date) {
        if addr.accepts() {
            load()
            return
        }
        if child == nil {
            return // childExited already reported the failure.
        }
        if Date() > deadline {
            showError("onvif-ui did not start listening on \(addr.text).")
            return
        }
        DispatchQueue.main.asyncAfter(deadline: .now() + 0.1) { [weak self] in
            self?.waitForPort(deadline: deadline)
        }
    }

    // MARK: window

    func buildWindow() {
        let config = WKWebViewConfiguration()
        config.mediaTypesRequiringUserActionForPlayback = []
        config.userContentController.add(ThemeMessages(self), name: Theme.messageName)
        web = WKWebView(frame: .zero, configuration: config)
        web.navigationDelegate = self
        web.uiDelegate = self
        web.allowsBackForwardNavigationGestures = false

        let visible = (NSScreen.main ?? NSScreen.screens.first)?.visibleFrame
            ?? NSRect(x: 0, y: 0, width: 1280, height: 820)
        let large = WindowSize.large(in: visible)
        window = NSWindow(
            contentRect: large,
            styleMask: [.titled, .closable, .miniaturizable, .resizable],
            backing: .buffered,
            defer: false
        )
        window.title = "ONVIF"
        window.minSize = NSSize(width: 640, height: 420)
        window.contentView = web
        // A saved frame is kept only when it already fills most of the
        // screen. The old 1280x820 default and other small frames leave the
        // page too short, so they are replaced by the large frame.
        // Setting the autosave name applies a saved frame, so the check runs
        // after it, and setFrame then saves the replacement.
        window.setFrameAutosaveName(WindowSize.autosaveName)
        let saved = UserDefaults.standard.string(forKey: "NSWindow Frame \(WindowSize.autosaveName)") != nil
        if !saved || !WindowSize.keeps(window.frame, contentHeight: web.frame.height, in: visible) {
            window.setFrame(large, display: false)
        }
        window.makeKeyAndOrderFront(nil)
        showMessage("Starting ONVIF…")
    }

    func load() {
        web.load(URLRequest(url: addr.url))
    }

    func showMessage(_ text: String) {
        let html = """
        <!doctype html><meta charset="utf-8">
        <style>
        :root { color-scheme: light dark; }
        body { margin: 0; height: 100vh; display: flex; align-items: center;
               justify-content: center; font: 14px -apple-system, sans-serif; color: #888; }
        </style><p>\(escape(text))</p>
        """
        web.loadHTMLString(html, baseURL: nil)
    }

    func showError(_ text: String) {
        showMessage(text + " Quit and open ONVIF again to retry.")
    }

    func escape(_ s: String) -> String {
        s.replacingOccurrences(of: "&", with: "&amp;")
            .replacingOccurrences(of: "<", with: "&lt;")
            .replacingOccurrences(of: ">", with: "&gt;")
    }

    @objc func reloadPage(_ sender: Any?) {
        if web.url?.host == addr.host {
            web.reload()
        } else if addr.accepts() {
            load()
        }
    }

    // MARK: navigation

    /// Only the local page is shown. Any other destination is dropped; it is
    /// never passed to a browser.
    func webView(_ webView: WKWebView, decidePolicyFor action: WKNavigationAction,
                 decisionHandler: @escaping (WKNavigationActionPolicy) -> Void) {
        let url = action.request.url
        if url?.scheme == "about" || (url?.host == addr.host && url?.port == Int(addr.port)) {
            decisionHandler(.allow)
        } else {
            decisionHandler(.cancel)
        }
    }

    func webView(_ webView: WKWebView, createWebViewWith config: WKWebViewConfiguration,
                 for action: WKNavigationAction, windowFeatures: WKWindowFeatures) -> WKWebView? {
        // target=_blank and window.open load in this window when they stay local.
        if let url = action.request.url, url.host == addr.host, url.port == Int(addr.port) {
            webView.load(action.request)
        }
        return nil
    }

    func webView(_ webView: WKWebView, runJavaScriptAlertPanelWithMessage message: String,
                 initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping () -> Void) {
        let a = NSAlert()
        a.messageText = message
        a.addButton(withTitle: "OK")
        a.beginSheetModal(for: window) { _ in completionHandler() }
    }

    func webView(_ webView: WKWebView, runJavaScriptConfirmPanelWithMessage message: String,
                 initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping (Bool) -> Void) {
        let a = NSAlert()
        a.messageText = message
        a.addButton(withTitle: "OK")
        a.addButton(withTitle: "Cancel")
        a.beginSheetModal(for: window) { r in completionHandler(r == .alertFirstButtonReturn) }
    }

    func webView(_ webView: WKWebView, runJavaScriptTextInputPanelWithPrompt prompt: String,
                 defaultText: String?, initiatedByFrame frame: WKFrameInfo,
                 completionHandler: @escaping (String?) -> Void) {
        let a = NSAlert()
        a.messageText = prompt
        let field = NSTextField(frame: NSRect(x: 0, y: 0, width: 260, height: 24))
        field.stringValue = defaultText ?? ""
        a.accessoryView = field
        a.addButton(withTitle: "OK")
        a.addButton(withTitle: "Cancel")
        a.beginSheetModal(for: window) { r in
            completionHandler(r == .alertFirstButtonReturn ? field.stringValue : nil)
        }
    }

    func webViewWebContentProcessDidTerminate(_ webView: WKWebView) {
        reloadPage(nil)
    }

    // MARK: menu

    func buildMenu() {
        let main = NSMenu()

        let appItem = NSMenuItem()
        let appMenu = NSMenu()
        appMenu.addItem(withTitle: "About ONVIF",
                        action: #selector(NSApplication.orderFrontStandardAboutPanel(_:)), keyEquivalent: "")
        appMenu.addItem(.separator())
        appMenu.addItem(withTitle: "Hide ONVIF", action: #selector(NSApplication.hide(_:)), keyEquivalent: "h")
        let others = appMenu.addItem(withTitle: "Hide Others",
                                     action: #selector(NSApplication.hideOtherApplications(_:)), keyEquivalent: "h")
        others.keyEquivalentModifierMask = [.command, .option]
        appMenu.addItem(withTitle: "Show All", action: #selector(NSApplication.unhideAllApplications(_:)), keyEquivalent: "")
        appMenu.addItem(.separator())
        appMenu.addItem(withTitle: "Quit ONVIF", action: #selector(NSApplication.terminate(_:)), keyEquivalent: "q")
        appItem.submenu = appMenu
        main.addItem(appItem)

        let editItem = NSMenuItem()
        let edit = NSMenu(title: "Edit")
        edit.addItem(withTitle: "Undo", action: Selector(("undo:")), keyEquivalent: "z")
        let redo = edit.addItem(withTitle: "Redo", action: Selector(("redo:")), keyEquivalent: "z")
        redo.keyEquivalentModifierMask = [.command, .shift]
        edit.addItem(.separator())
        edit.addItem(withTitle: "Cut", action: #selector(NSText.cut(_:)), keyEquivalent: "x")
        edit.addItem(withTitle: "Copy", action: #selector(NSText.copy(_:)), keyEquivalent: "c")
        edit.addItem(withTitle: "Paste", action: #selector(NSText.paste(_:)), keyEquivalent: "v")
        edit.addItem(withTitle: "Select All", action: #selector(NSText.selectAll(_:)), keyEquivalent: "a")
        editItem.submenu = edit
        main.addItem(editItem)

        let viewItem = NSMenuItem()
        let view = NSMenu(title: "View")
        view.addItem(withTitle: "Reload", action: #selector(reloadPage(_:)), keyEquivalent: "r")
        let full = view.addItem(withTitle: "Enter Full Screen",
                                action: #selector(NSWindow.toggleFullScreen(_:)), keyEquivalent: "f")
        full.keyEquivalentModifierMask = [.command, .control]
        viewItem.submenu = view
        main.addItem(viewItem)

        let windowItem = NSMenuItem()
        let win = NSMenu(title: "Window")
        win.addItem(withTitle: "Minimize", action: #selector(NSWindow.performMiniaturize(_:)), keyEquivalent: "m")
        win.addItem(withTitle: "Zoom", action: #selector(NSWindow.performZoom(_:)), keyEquivalent: "")
        win.addItem(withTitle: "Close", action: #selector(NSWindow.performClose(_:)), keyEquivalent: "w")
        windowItem.submenu = win
        main.addItem(windowItem)

        NSApp.mainMenu = main
        NSApp.windowsMenu = win
    }
}

let app = NSApplication.shared
let delegate = AppDelegate()
app.delegate = delegate
app.setActivationPolicy(.regular)
app.run()
