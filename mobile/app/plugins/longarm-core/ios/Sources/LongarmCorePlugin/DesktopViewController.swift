import AVFoundation
import AVKit
import Longarm
import UIKit
import WebKit

/// Longarm's remote desktop on iOS (docs/mobile.md): the Go core's stream
/// (CoreOpenDesktop) - H.264 access units, Annex B - rewritten as AVCC
/// sample buffers for an AVSampleBufferDisplayLayer (hardware decoding,
/// shown as it comes). Two touch modes: the trackpad - drag moves the
/// pointer, tap clicks, two-finger tap right-clicks, hold then drag drags -
/// and direct touch - tap clicks where you touch, drag drags (selects),
/// hold right-clicks; both: pinch zooms (around the fingers), three fingers
/// (or two side by side) scroll, two fingers move a zoomed view; four fingers
/// swipe screens / workspaces, all windows, the desktop.
///
/// The bar along the bottom is a web page of the core's (#/desk/<worker>,
/// web/src/mobile/DeskBar.tsx) in a web view of its own: the tab bar (the
/// touch mode, all windows, the keyboard, settings), the terminal's
/// keyboard, the settings sheet. It posts messages (DeskBridge); this
/// sends it the touch mode and the desktop's settings (window.longarmDesk).
final class DesktopViewController: UIViewController, CoreDesktopListenerProtocol, UIGestureRecognizerDelegate {
    // PC/AT set-1 scan codes (DesktopKey): a hardware keyboard's keys
    static let scEsc = 0x01, scBackspace = 0x0E, scTab = 0x0F, scEnter = 0x1C
    static let scUp = 0xE048, scDown = 0xE050, scLeft = 0xE04B, scRight = 0xE04D, scDelete = 0xE053

    private let worker: String
    private var desktop: CoreDesktop?
    let display = AVSampleBufferDisplayLayer() // (the floating window shows it too)
    private var format: CMVideoFormatDescription?
    private var sps: Data?, pps: Data?
    private var size = CGSize.zero // the remote display
    private var zoom: CGFloat = 1
    private var pointer = CGPoint.zero // display pixels
    private var dragging = false
    private let cursor = UIImageView()
    private var hot = CGPoint.zero
    private let note = UILabel()
    var pip: DeskPiP? // the floating window (DeskPiP)
    private let stats = UILabel() // top right: the stream's rate, total, time (tap: more)
    private var statsMore = false
    private var level = "" // auto's quality level now, for the stats' details
    private var sideWidth: CGFloat = 0 // the bar as a column on the right (sideways), else 0: along the bottom
    private var lock: UIInterfaceOrientationMask? // Rotate: the orientation held
    // the bar (DeskBar): its height as the page says, the keyboard's under it
    private var bar: WKWebView!
    private var barHeight: CGFloat = 0
    // of the bar's height (or column's width), what lies over the picture -
    // the actions panel - rather than taking its room: the picture stays put
    private var over: CGFloat = 0
    private var keyboard: CGFloat = 0
    // the quality asked for (internal/rdesk/quality): saved for next time
    private var preset = UserDefaults.standard.string(forKey: "desktopQuality") ?? "auto"
    // direct touch (tap where you touch) rather than the trackpad: saved too
    private var direct = UserDefaults.standard.string(forKey: "desktopTouch") == "direct"
    private var lastLocal: CFTimeInterval = 0 // when the pointer last moved here
    private var shownHint = false
    private var info = "null" // the desktop's settings (the core's Info JSON)

    init(worker: String) {
        self.worker = worker
        super.init(nibName: nil, bundle: nil)
    }

    required init?(coder: NSCoder) { fatalError("init(coder:) is not used") }

    override var prefersStatusBarHidden: Bool { true }
    override var prefersHomeIndicatorAutoHidden: Bool { true }
    // a drag from the picture's edge is the computer's, not the system's (a second swipe is)
    override var preferredScreenEdgesDeferringSystemGestures: UIRectEdge { .all }
    private var pictureSeen = false // "Connecting…" stays until the first frame shows

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = .black
        display.videoGravity = .resize
        view.layer.addSublayer(display)
        view.addSubview(cursor)
        note.textColor = .white
        note.backgroundColor = UIColor.black.withAlphaComponent(0.65)
        note.textAlignment = .center
        note.numberOfLines = 0
        note.text = "Connecting to \(worker)…"
        view.addSubview(note)
        makeBar()
        makeStats()
        makePiP()
        gestures()
        NotificationCenter.default.addObserver(self, selector: #selector(keyboardChanged(_:)),
                                               name: UIResponder.keyboardWillChangeFrameNotification, object: nil)
        DispatchQueue.global(qos: .userInitiated).async { [weak self] in
            guard let self else { return }
            var err: NSError?
            let d = CoreOpenDesktop(self.worker, 0, 30, 0, self.preset, self, &err)
            DispatchQueue.main.async {
                if let err { self.show("Can't open the desktop of \(self.worker): \(err.localizedDescription)") }
                self.desktop = d
            }
        }
    }

    override func viewDidLayoutSubviews() {
        super.viewDidLayoutSubviews()
        layoutBar()
        layout()
    }

    override func viewWillDisappear(_ animated: Bool) {
        super.viewWillDisappear(animated)
        desktop?.close()
        bar?.configuration.userContentController.removeScriptMessageHandler(forName: "longarmDesk")
    }

    // ------------------------------------------------------------ the bar (a web view)

    private func makeBar() {
        let config = WKWebViewConfiguration()
        config.userContentController.add(DeskBridge(self), name: "longarmDesk")
        bar = WKWebView(frame: .zero, configuration: config)
        bar.uiDelegate = self // the bar's confirm() (Lock, Sign out...): without it, always false
        bar.isOpaque = false
        bar.backgroundColor = .clear
        bar.scrollView.backgroundColor = .clear
        bar.scrollView.isScrollEnabled = false
        bar.scrollView.contentInsetAdjustmentBehavior = .never
        LongarmCorePlugin.hideInputAccessory(bar)
        view.addSubview(bar)
        if let page = LongarmCorePlugin.pageURL,
           let w = worker.addingPercentEncoding(withAllowedCharacters: .urlPathAllowed),
           let url = URL(string: page.components(separatedBy: "#")[0] + "#/desk/" + w) {
            bar.load(URLRequest(url: url))
        }
    }

    /// top right, small: the stream's rate, its total and the time, a tap
    /// adds the frame rate and the quality (Stats); no close button over
    /// the picture - Exit is in the bar's actions
    private func makeStats() {
        stats.font = .monospacedDigitSystemFont(ofSize: 11, weight: .medium)
        stats.textColor = UIColor.white.withAlphaComponent(0.9)
        stats.backgroundColor = UIColor.black.withAlphaComponent(0.4)
        stats.layer.cornerRadius = 8
        stats.layer.masksToBounds = true
        stats.textAlignment = .center
        stats.numberOfLines = 0
        stats.isUserInteractionEnabled = true
        stats.addGestureRecognizer(UITapGestureRecognizer(target: self, action: #selector(toggleStats)))
        stats.isHidden = true
        view.addSubview(stats)
    }

    @objc private func toggleStats() {
        statsMore.toggle()
        layoutStats()
    }

    private var lastStats = (bps: Int64(0), total: Int64(0), secs: 0, fps: 0)

    private func layoutStats() {
        let s = lastStats
        var text = "↓ \(Self.bytes(s.bps))/s · \(Self.bytes(s.total)) · \(Self.duration(s.secs))"
        if statsMore { text += "\n\(s.fps) fps" + (level.isEmpty ? "" : " · \(level)") }
        stats.text = text
        let size = stats.sizeThatFits(CGSize(width: 300, height: 60))
        let a = area, inset = view.safeAreaInsets
        stats.frame = CGRect(x: a.maxX - size.width - 18 - (sideWidth > 0 ? 0 : inset.right), y: inset.top + 8, width: size.width + 12, height: size.height + 6)
        stats.alpha = sideWidth > 0 && over > 0 ? 0 : 1 // the drawer open sideways: it would sit on it
    }

    static func bytes(_ n: Int64) -> String {
        let d = Double(n), kb = 1024.0, mb = kb * 1024, gb = mb * 1024
        if d >= gb { return String(format: "%.1f GB", d / gb) }
        if d >= mb { return String(format: "%.1f MB", d / mb) }
        if d >= kb { return String(format: "%.0f KB", d / kb) }
        return "\(n) B"
    }

    static func duration(_ s: Int) -> String {
        s >= 3600 ? String(format: "%d:%02d:%02d", s / 3600, s / 60 % 60, s % 60) : String(format: "%d:%02d", s / 60, s % 60)
    }

    private var landscape: Bool { view.bounds.width > view.bounds.height }

    override var supportedInterfaceOrientations: UIInterfaceOrientationMask { lock ?? .all }

    /// the actions' Rotate: the other orientation, held until Rotate again
    /// goes back the other way
    private func rotate() {
        let mask: UIInterfaceOrientationMask = landscape ? .portrait : .landscapeRight
        lock = mask
        if #available(iOS 16.0, *) {
            setNeedsUpdateOfSupportedInterfaceOrientations()
            view.window?.windowScene?.requestGeometryUpdate(.iOS(interfaceOrientations: mask))
        } else {
            UIDevice.current.setValue((mask == .portrait ? UIInterfaceOrientation.portrait : .landscapeRight).rawValue, forKey: "orientation")
        }
    }

    override func viewWillTransition(to size: CGSize, with coordinator: UIViewControllerTransitionCoordinator) {
        super.viewWillTransition(to: size, with: coordinator)
        coordinator.animate(alongsideTransition: nil) { _ in self.tell() } // the bar: a column sideways
    }

    private func layoutBar() {
        let b = view.bounds
        if sideWidth > 0 {
            bar.frame = CGRect(x: b.width - sideWidth, y: 0, width: sideWidth, height: b.height)
        } else {
            let h = barHeight > 0 ? barHeight : 60 + view.safeAreaInsets.bottom
            bar.frame = CGRect(x: 0, y: b.height - keyboard - h, width: b.width, height: h)
        }
        let v = visible
        note.frame = CGRect(x: v.minX + 20, y: v.midY - 40, width: v.width - 40, height: 80)
        layoutStats()
    }
    /// what of the picture shows: the area less the panel over it (notes go there)
    private var visible: CGRect {
        var a = area
        if sideWidth > 0 { a.size.width = max(0, a.width - over) } else { a.size.height = max(0, a.height - over) }
        return a
    }
    /// where the picture goes: left of the bar's column, or above the bar (and the keyboard)
    private var area: CGRect {
        let b = view.bounds
        if sideWidth > 0 { return CGRect(x: 0, y: 0, width: max(0, b.width - sideWidth + over), height: b.height) }
        return CGRect(x: 0, y: 0, width: b.width, height: max(0, b.height - keyboard - (barHeight > 0 ? barHeight - over : 60)))
    }

    @objc private func keyboardChanged(_ n: Notification) {
        guard let end = (n.userInfo?[UIResponder.keyboardFrameEndUserInfoKey] as? NSValue)?.cgRectValue else { return }
        let k = max(0, view.bounds.maxY - view.convert(end, from: nil).minY)
        guard k != keyboard else { return }
        keyboard = k
        UIView.animate(withDuration: 0.25) {
            self.layoutBar()
            self.layout()
        }
    }

    /// a message from the bar (DeskBar.tsx post)
    func received(_ m: [String: Any]) {
        switch m["t"] as? String {
        case "ready": tell()
        case "height":
            let o = CGFloat(m["over"] as? Double ?? 0)
            if let h = m["h"] as? Double, CGFloat(h) != barHeight || sideWidth > 0 || o != over {
                barHeight = CGFloat(h)
                sideWidth = 0
                over = o
                layoutBar()
                layout()
            }
        case "side":
            let o = CGFloat(m["over"] as? Double ?? 0)
            if let w = m["w"] as? Double, CGFloat(w) != sideWidth || o != over {
                sideWidth = CGFloat(w)
                over = o
                layoutBar()
                layout()
            }
        case "rotate": rotate()
        case "pip": startPiP()
        case "text": if let s = m["s"] as? String { type(s) }
        case "key":
            if let k = m["key"] as? String { try? desktop?.press(k, mods: m["mods"] as? String ?? "") }
        case "mode": toggleMode()
        case "quality":
            if let p = m["preset"] as? String {
                preset = p
                UserDefaults.standard.set(p, forKey: "desktopQuality")
                let d = desktop
                DispatchQueue.global(qos: .userInitiated).async { try? d?.setQuality(p) }
            }
        case "option":
            if let name = m["name"] as? String { try? desktop?.setOption(name, on: m["on"] as? Bool ?? false) }
        case "display":
            if let i = m["index"] as? Int { desktop?.switchDisplay(i) }
        case "cad": desktop?.secureAttention()
        case "note": if let t = m["text"] as? String { note(t) }
        case "close": dismiss(animated: true)
        default: break
        }
    }

    /// the bar's state: the touch mode, the desktop's settings
    private func tell() {
        let js = "window.longarmDesk && window.longarmDesk({mode: '\(direct ? "touch" : "trackpad")', landscape: \(landscape), info: \(info)})"
        bar.evaluateJavaScript(js)
    }

    private func show(_ text: String) {
        note.text = text
        note.isHidden = false
        view.bringSubviewToFront(note) // over the panel's view too: in the part of the picture that shows
    }

    // ------------------------------------------------------------ the stream (a core thread)

    func started(_ width: Int, height: Int, codec: String?, displays: Int) {
        DispatchQueue.main.async {
            let old = self.size, new = CGSize(width: width, height: height)
            self.size = new
            if old.width > 0, old.height > 0, abs(old.width / old.height - new.width / new.height) < 0.01 {
                // the same desktop in other pixels (auto quality's level, a
                // reconnect): it fills the same room, so the zoom and where it
                // was moved stay - the pointer at the same spot of it
                self.pointer = CGPoint(x: self.pointer.x * new.width / old.width, y: self.pointer.y * new.height / old.height)
            } else {
                // another display (or turned): fitted again
                self.pointer = CGPoint(x: width / 2, y: height / 2)
                self.zoom = 1
            }
            self.format = nil
            self.display.flush()
            if self.pictureSeen { self.note.isHidden = true } // the first: when its frame shows
            self.layout()
            if !self.shownHint {
                self.shownHint = true
                self.hint()
            }
        }
    }

    // the trackpad's hold-then-drag and its moves, and two-finger scroll /
    // move and pinch, go together
    func gestureRecognizer(_ g: UIGestureRecognizer, shouldRecognizeSimultaneouslyWith other: UIGestureRecognizer) -> Bool {
        let pair: Set<ObjectIdentifier> = [ObjectIdentifier(g), ObjectIdentifier(other)]
        return pair == [ObjectIdentifier(move), ObjectIdentifier(press)] || pair == [ObjectIdentifier(scroll), ObjectIdentifier(pinch)]
    }

    // a touch on the bar or a button is theirs
    func gestureRecognizer(_ g: UIGestureRecognizer, shouldReceive touch: UITouch) -> Bool {
        guard let v = touch.view else { return true }
        return !(v is UIControl) && !v.isDescendant(of: bar) && v !== stats // the stats: their own tap
    }

    func frame(_ data: Data?, key: Bool, seq: Int64) {
        guard let data else { return }
        DispatchQueue.main.async {
            self.enqueue(data)
            self.desktop?.ack(seq)
            if !self.pictureSeen {
                self.pictureSeen = true
                if self.note.text?.hasPrefix("Connecting") == true { self.note.isHidden = true }
            }
        }
    }

    func cursor(_ x: Int, y: Int, visible: Bool, shapeID: Int64, w: Int, h: Int, hotX: Int, hotY: Int, bgra: Data?) {
        let image = bgra.flatMap { Self.image(bgra: $0, w: w, h: h) }
        DispatchQueue.main.async {
            // the worker's position, unless the pointer moved here a moment
            // ago: its reports lag behind ours, and taking them made it jump back
            if !self.dragging && CACurrentMediaTime() - self.lastLocal > 1 { self.pointer = CGPoint(x: x, y: y) }
            if let image {
                self.cursor.image = image
                self.cursor.frame.size = image.size
                // the image is in pixels at the screen's scale: the hotspot too (an I-beam's, in
                // its middle, put it above where the click goes)
                self.hot = CGPoint(x: CGFloat(hotX) / image.scale, y: CGFloat(hotY) / image.scale)
            }
            self.cursor.isHidden = !visible
            self.placeCursor()
        }
    }

    // the quality in force reaches the bar with the settings (info)
    func quality(_ preset: String?, level: String?, fps: Int, kbps: Int) {
        let l = level ?? ""
        DispatchQueue.main.async { self.level = l }
    }

    func stats(_ bytesPerSec: Int64, totalBytes: Int64, seconds: Int, fps: Int) {
        DispatchQueue.main.async {
            self.lastStats = (bytesPerSec, totalBytes, seconds, fps)
            self.stats.isHidden = false
            self.layoutStats()
        }
    }

    func info(_ json: String?) {
        guard let json, !json.isEmpty else { return }
        DispatchQueue.main.async {
            self.info = json
            self.tell()
        }
    }

    func note(_ text: String?) {
        DispatchQueue.main.async {
            self.show(text ?? "")
            DispatchQueue.main.asyncAfter(deadline: .now() + 4) { self.note.isHidden = true }
        }
    }

    func ended(_ err: String?) {
        guard let err, !err.isEmpty else { return }
        DispatchQueue.main.async { self.show("Disconnected: \(err)") }
    }

    // ------------------------------------------------------------ H.264: Annex B to AVCC

    /// The NAL units of an Annex B access unit (start codes 00 00 01 / 00 00 00 01).
    static func nals(_ d: Data) -> [Data] {
        var out: [Data] = []
        let b = [UInt8](d)
        var i = 0, start = -1
        while i + 2 < b.count {
            if b[i] == 0, b[i + 1] == 0, b[i + 2] == 1 {
                if start >= 0 {
                    var end = i
                    if end > start, b[end - 1] == 0 { end -= 1 } // 4-byte start code
                    out.append(Data(b[start..<end]))
                }
                i += 3
                start = i
            } else {
                i += 1
            }
        }
        if start >= 0, start < b.count { out.append(Data(b[start...])) }
        return out
    }

    private func enqueue(_ au: Data) {
        var avcc = Data()
        for nal in Self.nals(au) where !nal.isEmpty {
            switch nal[nal.startIndex] & 0x1F {
            case 7: if sps != nal { sps = nal; format = nil }
            case 8: if pps != nal { pps = nal; format = nil }
            case 9: break // access unit delimiter
            default:
                var n = UInt32(nal.count).bigEndian
                avcc.append(Data(bytes: &n, count: 4))
                avcc.append(nal)
            }
        }
        if format == nil, let sps, let pps {
            format = Self.formatDescription(sps: sps, pps: pps)
        }
        guard let format, !avcc.isEmpty else { return }
        guard let sample = Self.sample(avcc, format: format) else { return }
        if display.status == .failed {
            display.flush()
            desktop?.keyframe()
        }
        display.enqueue(sample)
    }

    static func formatDescription(sps: Data, pps: Data) -> CMVideoFormatDescription? {
        var desc: CMVideoFormatDescription?
        sps.withUnsafeBytes { s in
            pps.withUnsafeBytes { p in
                let sets = [s.bindMemory(to: UInt8.self).baseAddress!, p.bindMemory(to: UInt8.self).baseAddress!]
                let sizes = [sps.count, pps.count]
                CMVideoFormatDescriptionCreateFromH264ParameterSets(
                    allocator: kCFAllocatorDefault, parameterSetCount: 2, parameterSetPointers: sets,
                    parameterSetSizes: sizes, nalUnitHeaderLength: 4, formatDescriptionOut: &desc)
            }
        }
        return desc
    }

    static func sample(_ avcc: Data, format: CMVideoFormatDescription) -> CMSampleBuffer? {
        var block: CMBlockBuffer?
        guard CMBlockBufferCreateWithMemoryBlock(
            allocator: kCFAllocatorDefault, memoryBlock: nil, blockLength: avcc.count, blockAllocator: kCFAllocatorDefault,
            customBlockSource: nil, offsetToData: 0, dataLength: avcc.count, flags: 0, blockBufferOut: &block) == noErr,
            let block else { return nil }
        avcc.withUnsafeBytes { raw in
            _ = CMBlockBufferReplaceDataBytes(with: raw.baseAddress!, blockBuffer: block, offsetIntoDestination: 0, dataLength: avcc.count)
        }
        var sample: CMSampleBuffer?
        var sizes = [avcc.count]
        guard CMSampleBufferCreateReady(
            allocator: kCFAllocatorDefault, dataBuffer: block, formatDescription: format, sampleCount: 1,
            sampleTimingEntryCount: 0, sampleTimingArray: nil, sampleSizeEntryCount: 1, sampleSizeArray: &sizes,
            sampleBufferOut: &sample) == noErr, let sample else { return nil }
        if let att = CMSampleBufferGetSampleAttachmentsArray(sample, createIfNecessary: true), CFArrayGetCount(att) > 0 {
            let dict = unsafeBitCast(CFArrayGetValueAtIndex(att, 0), to: CFMutableDictionary.self)
            CFDictionarySetValue(dict, Unmanaged.passUnretained(kCMSampleAttachmentKey_DisplayImmediately).toOpaque(),
                                 Unmanaged.passUnretained(kCFBooleanTrue).toOpaque())
        }
        return sample
    }

    static func image(bgra: Data, w: Int, h: Int) -> UIImage? {
        guard w > 0, h > 0, bgra.count >= w * h * 4 else { return nil }
        let cs = CGColorSpaceCreateDeviceRGB()
        let info = CGBitmapInfo(rawValue: CGImageAlphaInfo.premultipliedFirst.rawValue | CGBitmapInfo.byteOrder32Little.rawValue)
        guard let provider = CGDataProvider(data: bgra as CFData),
              let cg = CGImage(width: w, height: h, bitsPerComponent: 8, bitsPerPixel: 32, bytesPerRow: w * 4, space: cs,
                               bitmapInfo: info, provider: provider, decode: nil, shouldInterpolate: false, intent: .defaultIntent)
        else { return nil }
        return UIImage(cgImage: cg, scale: UIScreen.main.scale, orientation: .up)
    }


    // ------------------------------------------------------------ picture and pointer

    /// the remote display letterboxed in the area above the bar
    private var fit: CGFloat {
        let a = area
        guard size.width > 0, a.width > 0, a.height > 0 else { return 1 }
        return min(a.width / size.width, a.height / size.height)
    }

    private var origin = CGPoint.zero

    /// Places the picture: centred at zoom 1; zoomed, where two fingers
    /// moved it (origin), kept on the area.
    private func layout() {
        guard size.width > 0 else { return }
        let s = fit * zoom
        let w = size.width * s, h = size.height * s
        let a = area
        if zoom <= 1 {
            origin = CGPoint(x: a.minX + (a.width - w) / 2, y: a.minY + (a.height - h) / 2)
        } else {
            origin = CGPoint(x: w <= a.width ? a.minX + (a.width - w) / 2 : clamp(origin.x, a.maxX - w, a.minX),
                             y: h <= a.height ? a.minY + (a.height - h) / 2 : clamp(origin.y, a.maxY - h, a.minY))
        }
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        display.frame = CGRect(x: origin.x, y: origin.y, width: w, height: h)
        CATransaction.commit()
        placeCursor()
    }

    private func placeCursor() {
        let s = fit * zoom
        // the trackpad's pointer is what one follows: never smaller than a finger can track
        let base = max(cursor.image?.size.height ?? 20, 1)
        let k = max(1, zoom * 0.75, direct ? 0 : 22 / base)
        cursor.transform = CGAffineTransform(scaleX: k, y: k)
        cursor.frame.origin = CGPoint(x: origin.x + pointer.x * s - hot.x * k, y: origin.y + pointer.y * s - hot.y * k)
    }

    private func clamp(_ v: CGFloat, _ lo: CGFloat, _ hi: CGFloat) -> CGFloat { max(lo, min(hi, v)) }

    /// the pointer moved here: the worker's cursor reports lag behind it, so
    /// they're ignored a moment (cursor)
    private func movedLocally() {
        lastLocal = CACurrentMediaTime()
        desktop?.mouse(Int(pointer.x), y: Int(pointer.y), button: 0, down: false)
    }

    /// trackpad: the pointer moves by the finger's way, a little faster;
    /// zoomed, the view follows it near the area's edges
    private func moveBy(_ d: CGPoint) {
        let s = fit * zoom
        pointer.x = clamp(pointer.x + d.x / s * 1.4, 0, max(size.width - 1, 0))
        pointer.y = clamp(pointer.y + d.y / s * 1.4, 0, max(size.height - 1, 0))
        movedLocally()
        if zoom > 1 {
            let a = area.insetBy(dx: 40, dy: 40)
            let p = CGPoint(x: origin.x + pointer.x * s, y: origin.y + pointer.y * s)
            if p.x < a.minX { origin.x += a.minX - p.x } else if p.x > a.maxX { origin.x -= p.x - a.maxX }
            if p.y < a.minY { origin.y += a.minY - p.y } else if p.y > a.maxY { origin.y -= p.y - a.maxY }
            layout()
        } else {
            placeCursor()
        }
    }

    /// direct touch: the pointer goes under the finger
    private func moveTo(_ p: CGPoint) {
        let s = fit * zoom
        pointer.x = clamp((p.x - origin.x) / s, 0, max(size.width - 1, 0))
        pointer.y = clamp((p.y - origin.y) / s, 0, max(size.height - 1, 0))
        movedLocally()
        placeCursor()
    }

    private func button(_ b: Int, _ down: Bool) {
        lastLocal = CACurrentMediaTime()
        desktop?.mouse(Int(pointer.x), y: Int(pointer.y), button: b, down: down)
    }

    func click(_ b: Int) {
        button(b, true)
        button(b, false)
    }

    /// the bar's mode tab: trackpad (the pointer moves by the finger) or
    /// direct touch (it goes where you touch)
    private func toggleMode() {
        direct.toggle()
        UserDefaults.standard.set(direct ? "direct" : "trackpad", forKey: "desktopTouch")
        tell()
        hint()
    }

    /// what the fingers do, for a few seconds
    /// the mode, in a line (the gestures: Actions → Gestures, when wanted)
    private func hint() {
        note(direct ? "Touch: a tap clicks there · Actions → Gestures for the rest" : "Mouse pointer: drag moves it, a tap clicks · Actions → Gestures for the rest")
    }

    private var move: UIPanGestureRecognizer!, press: UILongPressGestureRecognizer!
    private var scroll: UIPanGestureRecognizer!, pinch: UIPinchGestureRecognizer!, scroll3: UIPanGestureRecognizer!
    private var swipe4: UIPanGestureRecognizer!

    private func gestures() {
        move = UIPanGestureRecognizer(target: self, action: #selector(onMove(_:)))
        move.maximumNumberOfTouches = 1
        scroll = UIPanGestureRecognizer(target: self, action: #selector(onScroll(_:)))
        scroll.minimumNumberOfTouches = 2
        scroll.maximumNumberOfTouches = 2
        let tap = UITapGestureRecognizer(target: self, action: #selector(onTap(_:)))
        let tap2 = UITapGestureRecognizer(target: self, action: #selector(onTwoFingerTap))
        tap2.numberOfTouchesRequired = 2
        pinch = UIPinchGestureRecognizer(target: self, action: #selector(onPinch(_:)))
        scroll3 = UIPanGestureRecognizer(target: self, action: #selector(onScroll3(_:)))
        scroll3.minimumNumberOfTouches = 3
        scroll3.maximumNumberOfTouches = 3
        swipe4 = UIPanGestureRecognizer(target: self, action: #selector(onSwipe4(_:)))
        swipe4.minimumNumberOfTouches = 4
        press = UILongPressGestureRecognizer(target: self, action: #selector(onPress(_:)))
        press.minimumPressDuration = 0.45
        for g in [move, scroll, tap, tap2, pinch, press, scroll3, swipe4] as [UIGestureRecognizer] {
            g.delegate = self
            view.addGestureRecognizer(g)
        }
    }

    @objc private func onMove(_ g: UIPanGestureRecognizer) {
        let p = g.location(in: view)
        if direct {
            // drag: press where it began, follow the finger, let go at the end
            switch g.state {
            case .began:
                let t = g.translation(in: view)
                moveTo(CGPoint(x: p.x - t.x, y: p.y - t.y))
                button(1, true)
                dragging = true
                moveTo(p)
            case .changed:
                moveTo(p)
            default:
                if dragging {
                    moveTo(p)
                    button(1, false)
                    dragging = false
                }
            }
            return
        }
        if dragging { return } // hold, then drag: onPress moves it
        moveBy(g.translation(in: view))
        g.setTranslation(.zero, in: view)
    }

    private var wheelAcc = CGPoint.zero // 1/120ths of a notch not sent yet

    /// scroll by the fingers' way, both axes, as content follows a finger on
    /// a phone (5/120 of a notch a point: a notch every 24 points), at the
    /// pointer - Windows scrolls what is under it
    private func scrollBy(_ t: CGPoint) {
        wheelAcc.x -= t.x * 5
        wheelAcc.y += t.y * 5
        let dx = Int(wheelAcc.x / 15) * 15, dy = Int(wheelAcc.y / 15) * 15 // in steps of 15: smooth, not every point
        if dx == 0 && dy == 0 { return }
        wheelAcc.x -= CGFloat(dx)
        wheelAcc.y -= CGFloat(dy)
        desktop?.wheel(dx, dy: dy)
    }

    /// scrolling: the pointer stays where it is (the last tap: what one works
    /// in), Windows scrolls what is under it
    private func scrollStart(_ g: UIGestureRecognizer) {
        wheelAcc = .zero
    }

    /// two fingers: put down side by side (within 30° of level) they are
    /// undecided until they move - up or down together they scroll, apart or
    /// together they zoom (then as below); otherwise pinch zooms and, zoomed
    /// in, they move the view (not zoomed: they scroll)
    private enum Two { case unknown, side, scroll, view }
    private var two = Two.unknown
    private var sideScale: CGFloat = 1 // side by side, undecided: how far they pinched
    private var sideMove = CGPoint.zero // ... and moved together

    private func twoMode(_ g: UIGestureRecognizer) -> Two {
        if two == .unknown && g.numberOfTouches >= 2 {
            let a = g.location(ofTouch: 0, in: view), b = g.location(ofTouch: 1, in: view)
            two = abs(a.y - b.y) <= abs(a.x - b.x) * 0.58 ? .side : .view // tan 30°
            sideScale = 1
            sideMove = .zero
        }
        return two
    }

    private func twoEnded() {
        if scroll.state != .began && scroll.state != .changed && pinch.state != .began && pinch.state != .changed { two = .unknown }
    }

    @objc private func onScroll(_ g: UIPanGestureRecognizer) {
        if g.state == .began { scrollStart(g) }
        let t = g.translation(in: view)
        g.setTranslation(.zero, in: view)
        defer { if g.state == .ended || g.state == .cancelled || g.state == .failed { twoEnded() } }
        if twoMode(g) == .side {
            // up or down together before they pinch: a scroll (what they moved so far too)
            sideMove.x += t.x
            sideMove.y += t.y
            guard abs(sideMove.y) > 10, abs(log(sideScale)) < 0.08 else { return }
            two = .scroll
            scrollBy(sideMove)
            return
        }
        if two == .view && zoom > 1 {
            origin.x += t.x
            origin.y += t.y
            layout()
            return
        }
        if two == .view && (pinch.state == .changed || pinch.state == .began) { return } // zooming in from 1
        scrollBy(t)
    }

    /// four fingers, when they go: sideways switch screens or workspaces,
    /// up all windows, down the desktop - the bar decides (DeskBar.tsx)
    @objc private func onSwipe4(_ g: UIPanGestureRecognizer) {
        guard g.state == .ended else { return }
        let t = g.translation(in: view)
        let js: String
        if abs(t.x) >= abs(t.y), abs(t.x) > 60 {
            js = "{swipe: \(t.x < 0 ? 1 : -1)}"
        } else if abs(t.y) > 60 {
            js = "{swipeUp: \(t.y < 0 ? 1 : -1)}"
        } else {
            return
        }
        bar.evaluateJavaScript("window.longarmDesk && window.longarmDesk(\(js))")
    }

    /// three fingers: scroll, whatever the zoom and mode
    @objc private func onScroll3(_ g: UIPanGestureRecognizer) {
        if g.numberOfTouches > 3 || swipe4.state == .began || swipe4.state == .changed { return } // four: a swipe
        if g.state == .began { scrollStart(g) }
        scrollBy(g.translation(in: view))
        g.setTranslation(.zero, in: view)
    }

    @objc private func onTap(_ g: UITapGestureRecognizer) {
        // the panel open: a tap on the picture closes it (UU's way), it doesn't click
        if over > 0 {
            bar.evaluateJavaScript("window.longarmDesk && window.longarmDesk({closePanel: true})")
            return
        }
        if direct { moveTo(g.location(in: view)) }
        click(1)
    }

    @objc private func onTwoFingerTap() { click(3) }

    /// pinch: zoom 1-5×, keeping the point between the fingers where it is
    @objc private func onPinch(_ g: UIPinchGestureRecognizer) {
        defer { if g.state == .ended || g.state == .cancelled || g.state == .failed { twoEnded() } }
        // scrolling side by side (onScroll), or three fingers: no zoom
        if g.numberOfTouches > 2 || scroll3.state == .began || scroll3.state == .changed || twoMode(g) == .scroll {
            g.scale = 1
            return
        }
        var scale = g.scale
        if two == .side {
            // side by side, apart or together before they scroll: a zoom (all of it so far)
            sideScale *= g.scale
            g.scale = 1
            guard abs(log(sideScale)) >= 0.08 else { return }
            two = .view
            scale = sideScale
        }
        let before = zoom
        zoom = clamp(zoom * scale, 1, 5)
        g.scale = 1
        if zoom != before {
            let c = g.location(in: view), k = zoom / before
            origin = CGPoint(x: c.x - (c.x - origin.x) * k, y: c.y - (c.y - origin.y) * k)
        }
        layout()
    }

    private var pressAt = CGPoint.zero

    /// hold: direct touch right-clicks there; the trackpad presses the button
    /// and drags with the finger
    @objc private func onPress(_ g: UILongPressGestureRecognizer) {
        let p = g.location(in: view)
        if direct {
            if g.state == .began {
                if dragging { button(1, false); dragging = false } // the drag that began: not one
                moveTo(p)
                click(3)
                UIImpactFeedbackGenerator(style: .medium).impactOccurred()
            }
            return
        }
        switch g.state {
        case .began:
            dragging = true
            pressAt = p
            button(1, true)
            UIImpactFeedbackGenerator(style: .medium).impactOccurred()
        case .changed:
            moveBy(CGPoint(x: p.x - pressAt.x, y: p.y - pressAt.y))
            pressAt = p
        default:
            if dragging {
                dragging = false
                button(1, false)
            }
        }
    }

    // ------------------------------------------------------------ keyboard

    func tap(_ scan: Int) {
        desktop?.key(scan, down: true)
        desktop?.key(scan, down: false)
    }

    /// text from the bar: Unicode; a line end is Enter
    func type(_ text: String) {
        var line = ""
        for c in text {
            if c == "\n" {
                if !line.isEmpty { desktop?.text(line); line = "" }
                tap(Self.scEnter)
            } else {
                line.append(c)
            }
        }
        if !line.isEmpty { desktop?.text(line) }
    }

    override func pressesBegan(_ presses: Set<UIPress>, with event: UIPressesEvent?) {
        // a hardware keyboard's keys that type no text
        var handled = false
        for p in presses {
            guard let k = p.key else { continue }
            let scan: Int? = switch k.keyCode {
            case .keyboardUpArrow: Self.scUp
            case .keyboardDownArrow: Self.scDown
            case .keyboardLeftArrow: Self.scLeft
            case .keyboardRightArrow: Self.scRight
            case .keyboardEscape: Self.scEsc
            case .keyboardTab: Self.scTab
            case .keyboardDeleteForward: Self.scDelete
            default: nil
            }
            if let scan { tap(scan); handled = true }
        }
        if !handled { super.pressesBegan(presses, with: event) }
    }
}

/// The bar's messages (WKScriptMessageHandler), to the viewer without
/// keeping it (the web view's content controller keeps its handlers).
final class DeskBridge: NSObject, WKScriptMessageHandler {
    private weak var viewer: DesktopViewController?

    init(_ viewer: DesktopViewController) {
        self.viewer = viewer
    }

    func userContentController(_ c: WKUserContentController, didReceive message: WKScriptMessage) {
        guard let m = message.body as? [String: Any] else { return }
        viewer?.received(m)
    }
}

// ------------------------------------------------------------ the floating window

/// The actions' "Floating window": the picture in the system's picture in
/// picture (iOS 15: the sample buffer layer itself), over other apps - a
/// live stream, never paused. The app runs on meanwhile (UIBackgroundModes
/// audio, an AVAudioSession for playback); back to the viewer from the
/// window's button.
final class DeskPiP: NSObject, AVPictureInPictureControllerDelegate {
    let controller: AVPictureInPictureController

    init?(layer: AVSampleBufferDisplayLayer) {
        guard AVPictureInPictureController.isPictureInPictureSupported() else { return nil }
        controller = AVPictureInPictureController(contentSource: .init(sampleBufferDisplayLayer: layer, playbackDelegate: DeskPiPPlayback.shared))
        super.init()
        controller.delegate = self
        controller.requiresLinearPlayback = true
    }

    func start() {
        try? AVAudioSession.sharedInstance().setCategory(.playback, mode: .moviePlayback)
        try? AVAudioSession.sharedInstance().setActive(true)
        controller.startPictureInPicture()
    }

    func pictureInPictureController(_ c: AVPictureInPictureController, restoreUserInterfaceForPictureInPictureStopWithCompletionHandler done: @escaping (Bool) -> Void) {
        done(true)
    }

}


/// A live stream: no time range to seek in, never paused.
final class DeskPiPPlayback: NSObject, AVPictureInPictureSampleBufferPlaybackDelegate {
    static let shared = DeskPiPPlayback()
    func pictureInPictureController(_ c: AVPictureInPictureController, setPlaying playing: Bool) {}
    func pictureInPictureControllerTimeRangeForPlayback(_ c: AVPictureInPictureController) -> CMTimeRange {
        CMTimeRange(start: .negativeInfinity, duration: .positiveInfinity)
    }
    func pictureInPictureControllerIsPlaybackPaused(_ c: AVPictureInPictureController) -> Bool { false }
    func pictureInPictureController(_ c: AVPictureInPictureController, didTransitionToRenderSize size: CMVideoDimensions) {}
    func pictureInPictureController(_ c: AVPictureInPictureController, skipByInterval interval: CMTime, completion: @escaping () -> Void) { completion() }
}

extension DesktopViewController {
    /// the floating window, where the system has one (an iPad, an iPhone with iOS 15)
    func makePiP() {
        pip = DeskPiP(layer: display)
    }

    func startPiP() {
        guard let pip else {
            note("No floating window on this device")
            return
        }
        pip.start()
    }
}

// The bar's JavaScript dialogs: a WKWebView shows none of its own (confirm()
// answered false - what asks first never happened).
extension DesktopViewController: WKUIDelegate {
    func webView(_ webView: WKWebView, runJavaScriptConfirmPanelWithMessage message: String, initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping (Bool) -> Void) {
        let a = UIAlertController(title: nil, message: message, preferredStyle: .alert)
        a.addAction(UIAlertAction(title: "Cancel", style: .cancel) { _ in completionHandler(false) })
        a.addAction(UIAlertAction(title: "OK", style: .default) { _ in completionHandler(true) })
        present(a, animated: true)
    }

    func webView(_ webView: WKWebView, runJavaScriptAlertPanelWithMessage message: String, initiatedByFrame frame: WKFrameInfo, completionHandler: @escaping () -> Void) {
        let a = UIAlertController(title: nil, message: message, preferredStyle: .alert)
        a.addAction(UIAlertAction(title: "OK", style: .default) { _ in completionHandler() })
        present(a, animated: true)
    }
}
