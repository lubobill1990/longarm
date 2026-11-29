import AVFoundation
import Longarm
import UIKit

/// Longarm's remote desktop on iOS (docs/mobile.md): the Go core's stream
/// (CoreOpenDesktop) - H.264 access units, Annex B - rewritten as AVCC
/// sample buffers for an AVSampleBufferDisplayLayer (hardware decoding,
/// shown as it comes). Two touch modes (the bar's mode button): the
/// trackpad - drag moves the pointer, tap clicks, two-finger tap
/// right-clicks, hold then drag drags - and direct touch - tap clicks where
/// you touch, drag drags (selects), hold right-clicks; both: two fingers
/// scroll, pinch zooms. The keyboard button types (text as Unicode;
/// Backspace, Enter, arrows as keys); the bar has Esc, the Windows key,
/// Ctrl+Alt+Del, a right-click and the picture quality.
final class DesktopViewController: UIViewController, CoreDesktopListenerProtocol, UIGestureRecognizerDelegate {
    // PC/AT set-1 scan codes (DesktopKey)
    static let scEsc = 0x01, scBackspace = 0x0E, scTab = 0x0F, scEnter = 0x1C, scWin = 0xE05B
    static let scUp = 0xE048, scDown = 0xE050, scLeft = 0xE04B, scRight = 0xE04D, scDelete = 0xE053

    private let worker: String
    private var desktop: CoreDesktop?
    private let display = AVSampleBufferDisplayLayer()
    private var format: CMVideoFormatDescription?
    private var sps: Data?, pps: Data?
    private var size = CGSize.zero // the remote display
    private var zoom: CGFloat = 1
    private var pointer = CGPoint.zero // display pixels
    private var dragging = false
    private let cursor = UIImageView()
    private var hot = CGPoint.zero
    private let note = UILabel()
    private let keys = KeyView()
    private let qualityButton = UIButton(type: .system)
    // the quality asked for (internal/rdesk/quality): saved for next time
    private var preset = UserDefaults.standard.string(forKey: "desktopQuality") ?? "auto"
    // direct touch (tap where you touch) rather than the trackpad: saved too
    private var direct = UserDefaults.standard.string(forKey: "desktopTouch") == "direct"
    private let modeButton = UIButton(type: .system)
    private var lastLocal: CFTimeInterval = 0 // when the pointer last moved here
    private var shownHint = false

    init(worker: String) {
        self.worker = worker
        super.init(nibName: nil, bundle: nil)
    }

    required init?(coder: NSCoder) { fatalError("init(coder:) is not used") }

    override var prefersStatusBarHidden: Bool { true }
    override var prefersHomeIndicatorAutoHidden: Bool { true }

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = .black
        display.videoGravity = .resize
        view.layer.addSublayer(display)
        view.addSubview(cursor)
        keys.desktop = self
        view.addSubview(keys)
        note.textColor = .white
        note.backgroundColor = UIColor.black.withAlphaComponent(0.65)
        note.textAlignment = .center
        note.numberOfLines = 0
        note.text = "Connecting to \(worker)…"
        view.addSubview(note)
        view.addSubview(bar())
        gestures()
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
        note.frame = CGRect(x: 20, y: view.bounds.midY - 40, width: view.bounds.width - 40, height: 80)
        layout()
    }

    override func viewWillDisappear(_ animated: Bool) {
        super.viewWillDisappear(animated)
        desktop?.close()
    }

    /// The bar's buttons: fills, no borders (a press darkens them); an
    /// icon's round, a word's a rounded rectangle.
    private static func style(_ b: UIButton, _ label: String, symbol: String? = nil) {
        var c = UIButton.Configuration.filled()
        c.baseBackgroundColor = UIColor.white.withAlphaComponent(0.16)
        c.baseForegroundColor = .white
        c.cornerStyle = .capsule
        if let symbol = symbol {
            c.image = UIImage(systemName: symbol, withConfiguration: UIImage.SymbolConfiguration(pointSize: 15, weight: .semibold))
            c.contentInsets = NSDirectionalEdgeInsets(top: 9, leading: 9, bottom: 9, trailing: 9)
            b.accessibilityLabel = label
            b.widthAnchor.constraint(equalTo: b.heightAnchor).isActive = true
        } else {
            c.title = label
            c.cornerStyle = .medium
            c.contentInsets = NSDirectionalEdgeInsets(top: 8, leading: 12, bottom: 8, trailing: 12)
            c.titleTextAttributesTransformer = UIConfigurationTextAttributesTransformer { a in
                var a = a
                a.font = UIFont.systemFont(ofSize: 14, weight: .medium)
                return a
            }
        }
        b.configuration = c
    }

    private static func retitle(_ b: UIButton, _ title: String) {
        b.configuration?.title = title
    }

    private func bar() -> UIScrollView {
        // (label, SF Symbol or nil: a word, action)
        let items: [(String, String?, () -> Void)] = [
            ("Close", "xmark", { [weak self] in self?.dismiss(animated: true) }),
            ("Keyboard", "keyboard", { [weak self] in self?.toggleKeyboard() }),
            ("Esc", nil, { [weak self] in self?.tap(Self.scEsc) }),
            ("Win", nil, { [weak self] in self?.tap(Self.scWin) }),
            ("Right-click", nil, { [weak self] in self?.click(3) }),
            ("Ctrl+Alt+Del", nil, { [weak self] in self?.desktop?.secureAttention() }),
        ]
        let stack = UIStackView()
        stack.axis = .horizontal
        stack.spacing = 8
        stack.backgroundColor = UIColor.black.withAlphaComponent(0.55)
        stack.layoutMargins = UIEdgeInsets(top: 6, left: 10, bottom: 6, right: 10)
        stack.isLayoutMarginsRelativeArrangement = true
        stack.alignment = .center
        for (label, symbol, action) in items {
            let b = UIButton(type: .system)
            Self.style(b, label, symbol: symbol)
            b.addAction(UIAction { _ in action() }, for: .touchUpInside)
            stack.addArrangedSubview(b)
        }
        Self.style(modeButton, direct ? "Touch" : "Trackpad")
        modeButton.addAction(UIAction { [weak self] _ in self?.toggleMode() }, for: .touchUpInside)
        stack.insertArrangedSubview(modeButton, at: 2)
        Self.style(qualityButton, Self.qualityLabel(preset, ""))
        qualityButton.addAction(UIAction { [weak self] _ in self?.chooseQuality() }, for: .touchUpInside)
        stack.addArrangedSubview(qualityButton)
        // a narrow screen: the bar scrolls sideways
        let scroller = UIScrollView()
        scroller.showsHorizontalScrollIndicator = false
        scroller.translatesAutoresizingMaskIntoConstraints = false
        stack.translatesAutoresizingMaskIntoConstraints = false
        scroller.addSubview(stack)
        NSLayoutConstraint.activate([
            stack.leadingAnchor.constraint(equalTo: scroller.contentLayoutGuide.leadingAnchor),
            stack.trailingAnchor.constraint(equalTo: scroller.contentLayoutGuide.trailingAnchor),
            stack.topAnchor.constraint(equalTo: scroller.contentLayoutGuide.topAnchor),
            stack.bottomAnchor.constraint(equalTo: scroller.contentLayoutGuide.bottomAnchor),
            stack.heightAnchor.constraint(equalTo: scroller.frameLayoutGuide.heightAnchor),
        ])
        DispatchQueue.main.async { [weak self] in
            guard let self else { return }
            NSLayoutConstraint.activate([
                scroller.topAnchor.constraint(equalTo: self.view.safeAreaLayoutGuide.topAnchor),
                scroller.leadingAnchor.constraint(equalTo: self.view.safeAreaLayoutGuide.leadingAnchor),
                scroller.trailingAnchor.constraint(lessThanOrEqualTo: self.view.safeAreaLayoutGuide.trailingAnchor),
                scroller.widthAnchor.constraint(lessThanOrEqualTo: stack.widthAnchor),
                scroller.heightAnchor.constraint(equalTo: stack.heightAnchor),
            ])
            let fill = scroller.widthAnchor.constraint(equalTo: stack.widthAnchor)
            fill.priority = .defaultHigh
            fill.isActive = true
        }
        return scroller
    }

    private func show(_ text: String) {
        note.text = text
        note.isHidden = false
    }

    // ------------------------------------------------------------ the stream (a core thread)

    func started(_ width: Int, height: Int, codec: String?, displays: Int) {
        DispatchQueue.main.async {
            self.size = CGSize(width: width, height: height)
            self.pointer = CGPoint(x: width / 2, y: height / 2)
            self.format = nil
            self.display.flush()
            self.note.isHidden = true
            self.layout()
            if !self.shownHint {
                self.shownHint = true
                self.hint()
            }
        }
    }

    // the trackpad's hold-then-drag and its moves, and two-finger scroll and
    // pinch, go together
    func gestureRecognizer(_ g: UIGestureRecognizer, shouldRecognizeSimultaneouslyWith other: UIGestureRecognizer) -> Bool {
        let pair: Set<ObjectIdentifier> = [ObjectIdentifier(g), ObjectIdentifier(other)]
        return pair == [ObjectIdentifier(move), ObjectIdentifier(press)] || pair == [ObjectIdentifier(scroll), ObjectIdentifier(pinch)]
    }

    // a touch on the bar is the bar's
    func gestureRecognizer(_ g: UIGestureRecognizer, shouldReceive touch: UITouch) -> Bool {
        !(touch.view is UIControl)
    }

    func frame(_ data: Data?, key: Bool, seq: Int64) {
        guard let data else { return }
        DispatchQueue.main.async {
            self.enqueue(data)
            self.desktop?.ack(seq)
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
                self.hot = CGPoint(x: hotX, y: hotY)
            }
            self.cursor.isHidden = !visible
            self.placeCursor()
        }
    }

    func quality(_ preset: String?, level: String?, fps: Int, kbps: Int) {
        let label = Self.qualityLabel(preset ?? "", level ?? "")
        DispatchQueue.main.async { Self.retitle(self.qualityButton, label) }
    }

    /// the bar's quality button: "Auto: low", "Balanced"
    static func qualityLabel(_ preset: String, _ level: String) -> String {
        if preset.isEmpty { return "Quality" }
        var name = preset.prefix(1).uppercased() + preset.dropFirst()
        if preset == "auto" && !level.isEmpty { name += ": " + level }
        return name
    }

    /// the quality presets (CoreQualityPresets): fewer pixels, frames and bits for a slow connection
    private func chooseQuality() {
        let sheet = UIAlertController(title: "Picture quality", message: nil, preferredStyle: .actionSheet)
        for line in CoreQualityPresets().split(separator: "\n") {
            let parts = line.split(separator: "\t", maxSplits: 1).map(String.init)
            guard let name = parts.first else { continue }
            let label = (parts.count > 1 ? parts[1] : name) + (name == preset ? " ✓" : "")
            sheet.addAction(UIAlertAction(title: label, style: .default) { [weak self] _ in
                guard let self else { return }
                self.preset = name
                UserDefaults.standard.set(name, forKey: "desktopQuality")
                Self.retitle(self.qualityButton, Self.qualityLabel(name, ""))
                let d = self.desktop
                DispatchQueue.global(qos: .userInitiated).async { try? d?.setQuality(name) }
            })
        }
        sheet.addAction(UIAlertAction(title: "Cancel", style: .cancel))
        sheet.popoverPresentationController?.sourceView = qualityButton // iPad
        present(sheet, animated: true)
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

    /// the remote display letterboxed in the view
    private var fit: CGFloat {
        guard size.width > 0, view.bounds.width > 0 else { return 1 }
        return min(view.bounds.width / size.width, view.bounds.height / size.height)
    }

    private var origin = CGPoint.zero

    /// Places the picture: centred at zoom 1; zoomed, the trackpad follows
    /// the pointer, direct touch keeps where two fingers moved it (origin).
    private func layout() {
        guard size.width > 0 else { return }
        let s = fit * zoom
        let w = size.width * s, h = size.height * s
        let b = view.bounds
        var o: CGPoint
        if zoom <= 1 {
            o = CGPoint(x: (b.width - w) / 2, y: (b.height - h) / 2)
        } else if direct {
            o = CGPoint(x: clamp(origin.x, b.width - w, 0), y: clamp(origin.y, b.height - h, 0))
        } else {
            o = CGPoint(x: clamp(b.width / 2 - pointer.x * s, b.width - w, 0), y: clamp(b.height / 2 - pointer.y * s, b.height - h, 0))
        }
        origin = o
        CATransaction.begin()
        CATransaction.setDisableActions(true)
        display.frame = CGRect(x: o.x, y: o.y, width: w, height: h)
        CATransaction.commit()
        placeCursor()
    }

    private func placeCursor() {
        let s = fit * zoom
        let k = max(1, zoom * 0.75)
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

    /// trackpad: the pointer moves by the finger's way, a little faster
    private func moveBy(_ d: CGPoint) {
        let s = fit * zoom
        pointer.x = clamp(pointer.x + d.x / s * 1.4, 0, max(size.width - 1, 0))
        pointer.y = clamp(pointer.y + d.y / s * 1.4, 0, max(size.height - 1, 0))
        movedLocally()
        if zoom > 1 { layout() } else { placeCursor() }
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

    /// the bar's mode button: trackpad (the pointer moves by the finger) or
    /// direct touch (it goes where you touch)
    private func toggleMode() {
        direct.toggle()
        UserDefaults.standard.set(direct ? "direct" : "trackpad", forKey: "desktopTouch")
        Self.retitle(modeButton, direct ? "Touch" : "Trackpad")
        layout()
        hint()
    }

    /// what the fingers do, for a few seconds
    private func hint() {
        note(direct
            ? "Touch: tap clicks there · drag selects / drags · hold: right-click · two fingers: scroll, pinch: zoom (zoomed: two fingers move the view)"
            : "Trackpad: drag moves the pointer · tap clicks · two-finger tap: right-click · hold, then drag: select / drag · two fingers: scroll, pinch: zoom")
    }

    private var move: UIPanGestureRecognizer!, press: UILongPressGestureRecognizer!
    private var scroll: UIPanGestureRecognizer!, pinch: UIPinchGestureRecognizer!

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
        press = UILongPressGestureRecognizer(target: self, action: #selector(onPress(_:)))
        press.minimumPressDuration = 0.45
        for g in [move, scroll, tap, tap2, pinch, press] as [UIGestureRecognizer] {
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

    private var wheel: CGFloat = 0

    /// two fingers: they scroll, or move a zoomed picture in direct touch
    @objc private func onScroll(_ g: UIPanGestureRecognizer) {
        let t = g.translation(in: view)
        g.setTranslation(.zero, in: view)
        if pinch.state == .changed { return } // a pinch: zoom only
        if direct && zoom > 1 {
            origin.x += t.x
            origin.y += t.y
            layout()
            return
        }
        wheel += t.y
        while abs(wheel) > 24 {
            desktop?.wheel(0, dy: wheel > 0 ? 120 : -120)
            wheel -= wheel > 0 ? 24 : -24
        }
    }

    @objc private func onTap(_ g: UITapGestureRecognizer) {
        if direct { moveTo(g.location(in: view)) }
        click(1)
    }

    @objc private func onTwoFingerTap() { click(3) }

    @objc private func onPinch(_ g: UIPinchGestureRecognizer) {
        let before = zoom
        zoom = clamp(zoom * g.scale, 1, 5)
        g.scale = 1
        if direct && zoom != before { // keep the point between the fingers where it is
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

    func type(_ text: String) {
        if text == "\n" { tap(Self.scEnter) } else { desktop?.text(text) }
    }

    private func toggleKeyboard() {
        if keys.isFirstResponder { keys.resignFirstResponder() } else { keys.becomeFirstResponder() }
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

/// The keyboard's target: text as Unicode, Backspace and Return as keys.
final class KeyView: UIView, UIKeyInput {
    weak var desktop: DesktopViewController?
    var autocorrectionType: UITextAutocorrectionType = .no
    var autocapitalizationType: UITextAutocapitalizationType = .none
    var spellCheckingType: UITextSpellCheckingType = .no
    var smartQuotesType: UITextSmartQuotesType = .no
    var smartDashesType: UITextSmartDashesType = .no
    var keyboardType: UIKeyboardType = .asciiCapable

    override var canBecomeFirstResponder: Bool { true }
    var hasText: Bool { true } // Backspace always reaches deleteBackward
    func insertText(_ text: String) { desktop?.type(text) }
    func deleteBackward() { desktop?.tap(DesktopViewController.scBackspace) }
}
