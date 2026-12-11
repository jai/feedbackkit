import Darwin
import Foundation
#if os(iOS)
import UIKit
#endif

/// TEMPORARY diagnostic for #60, never merged: with `FEEDBACKDEMO_LAUNCH_PROBE=<path>`, appends each launch step's
/// time since the process started, and the longest main-thread stalls in the first 90 s, to `<path>`.
enum DemoLaunchProbe {
    private static let path = ProcessInfo.processInfo.environment["FEEDBACKDEMO_LAUNCH_PROBE"]
    private static let lock = NSLock()
    nonisolated(unsafe) private static var started = false

    static func mark(_ step: String) {
        guard let path else { return }
        var line = String(format: "%@ %.3fs thread=%@", step, sinceExec(), Thread.isMainThread ? "main" : "other")
        if let called = ProcessInfo.processInfo.environment["FEEDBACKDEMO_LAUNCH_CALLED"].flatMap(Double.init) {
            line += String(
                format: " sinceLaunchCall=%.3fs execAfterLaunchCall=%.3fs",
                Date().timeIntervalSince1970 - called, execTime() - called
            )
        }
        line += "\n"
        lock.lock()
        defer { lock.unlock() }
        if let handle = FileHandle(forWritingAtPath: path) {
            handle.seekToEndOfFile()
            handle.write(Data(line.utf8))
            try? handle.close()
        } else {
            FileManager.default.createFile(atPath: path, contents: Data(line.utf8))
        }
    }

    /// Starts the watchdog and the active-state observer once.
    static func startIfRequested() {
        guard path != nil, !started else { return }
        started = true
        mark("probe-start")
        #if os(iOS)
        NotificationCenter.default.addObserver(
            forName: UIApplication.didFinishLaunchingNotification, object: nil, queue: nil
        ) { _ in mark("did-finish-launching") }
        NotificationCenter.default.addObserver(
            forName: UIApplication.didBecomeActiveNotification, object: nil, queue: nil
        ) { _ in mark("did-become-active") }
        #endif
        Thread {
            var stalls: [(at: Double, length: Double)] = []
            let deadline = Date().addingTimeInterval(90)
            while Date() < deadline {
                let sent = Date()
                let at = sinceExec()
                // apple-lint: allow no-blocking-wait: the watchdog thread must block to time the main thread
                let semaphore = DispatchSemaphore(value: 0)
                DispatchQueue.main.async { semaphore.signal() }
                // apple-lint: allow no-blocking-wait: the watchdog thread must block to time the main thread
                semaphore.wait()
                let length = Date().timeIntervalSince(sent)
                if length > 0.25 { stalls.append((at, length)) }
                // apple-lint: allow no-blocking-wait: the watchdog thread must block to time the main thread
                Thread.sleep(forTimeInterval: 0.1)
            }
            let worst = stalls.sorted { $0.length > $1.length }.prefix(8)
                .map { String(format: "%.1fs@%.1fs", $0.length, $0.at) }.joined(separator: " ")
            mark("main-stalls>0.25s count=\(stalls.count) worst=[\(worst)]")
        }.start()
    }

    private static func sinceExec() -> Double {
        Date().timeIntervalSince1970 - execTime()
    }

    private static func execTime() -> Double {
        var info = kinfo_proc()
        var size = MemoryLayout<kinfo_proc>.stride
        var mib: [Int32] = [CTL_KERN, KERN_PROC, KERN_PROC_PID, getpid()]
        guard sysctl(&mib, 4, &info, &size, nil, 0) == 0 else { return -1 }
        let start = info.kp_proc.p_un.__p_starttime
        return Double(start.tv_sec) + Double(start.tv_usec) / 1_000_000
    }
}
