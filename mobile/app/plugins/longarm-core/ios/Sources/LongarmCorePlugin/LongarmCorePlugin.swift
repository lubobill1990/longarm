import Capacitor
import Foundation
import Longarm
import UIKit
import WebKit

/// Starts the Longarm Go core (mobile/core) with its config in the app's
/// Application Support directory and resolves with its page's URL
/// (127.0.0.1, token included; desktop=1: this app has the native desktop
/// viewer), which the loader page opens. The page's
/// longarm-native://desktop?worker=W links open DesktopViewController.
@objc(LongarmCorePlugin)
public class LongarmCorePlugin: CAPPlugin, CAPBridgedPlugin {
    public let identifier = "LongarmCorePlugin"
    public let jsName = "LongarmCore"
    public let pluginMethods: [CAPPluginMethod] = [
        CAPPluginMethod(name: "start", returnType: CAPPluginReturnPromise)
    ]

    override public func load() {
        // The Go runtime's iOS start-up (gomobile) makes the app bundle the
        // working directory. Capacitor's router resolves the empty path
        // against it - URL(fileURLWithPath: "") - sees an "app" extension
        // and serves the public directory itself: the first load fails
        // ("The file "public" couldn't be opened"). Back to "/" before it.
        let cwd = FileManager.default.currentDirectoryPath
        if cwd != "/" {
            NSLog("LongarmCore: working directory %@: back to /", cwd)
            FileManager.default.changeCurrentDirectoryPath("/")
        }
        // iOS ends an app's connections (and the page server's listening
        // socket) while it is away: dial again, listen again, on return
        NotificationCenter.default.addObserver(forName: UIApplication.willEnterForegroundNotification, object: nil, queue: nil) { _ in
            DispatchQueue.global(qos: .utility).async { CoreReconnect() }
        }
        // the page's routes are its history (#/w/...): the edge swipe goes back
        DispatchQueue.main.async { [weak self] in
            guard let webView = self?.bridge?.webView else { return }
            webView.allowsBackForwardNavigationGestures = true
            LongarmCorePlugin.hideInputAccessory(webView)
        }
    }

    /// The row WKWebView puts over the keyboard for a form field (previous,
    /// next, done) does nothing for the terminal's input - and takes a row
    /// of the screen: gone. Its content view gets a subclass of its own
    /// class with no inputAccessoryView (what Capacitor's Keyboard plugin
    /// does).
    /// the core's page (token included): the desktop viewer's bar is a page of it
    static var pageURL: String?

    static func hideInputAccessory(_ webView: WKWebView) {
        guard let content = webView.scrollView.subviews.first(where: { String(describing: type(of: $0)).hasPrefix("WKContent") }),
              let base: AnyClass = object_getClass(content) else { return }
        let name = "\(NSStringFromClass(base))_LongarmNoAccessory"
        var cls: AnyClass? = NSClassFromString(name)
        if cls == nil, let sub = objc_allocateClassPair(base, name, 0) {
            let sel = #selector(getter: UIResponder.inputAccessoryView)
            if let m = class_getInstanceMethod(UIView.self, sel) {
                let none: @convention(block) (AnyObject) -> AnyObject? = { _ in nil }
                class_addMethod(sub, sel, imp_implementationWithBlock(none), method_getTypeEncoding(m))
            }
            objc_registerClassPair(sub)
            cls = sub
        }
        if let cls = cls { object_setClass(content, cls) }
    }

    @objc func start(_ call: CAPPluginCall) {
        DispatchQueue.global(qos: .userInitiated).async {
            do {
                let dir = try FileManager.default.url(
                    for: .applicationSupportDirectory, in: .userDomainMask, appropriateFor: nil, create: true)
                var err: NSError?
                let url = CoreStart(dir.path, &err)
                if let err = err {
                    NSLog("LongarmCore: start: %@", err.localizedDescription)
                    call.reject(err.localizedDescription)
                    return
                }
                LongarmCorePlugin.pageURL = url
                call.resolve(["url": url + "&desktop=1"])
            } catch {
                call.reject(error.localizedDescription)
            }
        }
    }

    override public func shouldOverrideLoad(_ navigationAction: WKNavigationAction) -> NSNumber? {
        guard let url = navigationAction.request.url, url.scheme == "longarm-native" else { return nil }
        if url.host == "desktop",
           let worker = URLComponents(url: url, resolvingAgainstBaseURL: false)?.queryItems?.first(where: { $0.name == "worker" })?.value {
            DispatchQueue.main.async {
                let vc = DesktopViewController(worker: worker)
                vc.modalPresentationStyle = .fullScreen
                self.bridge?.viewController?.present(vc, animated: true)
            }
        }
        return true
    }
}
