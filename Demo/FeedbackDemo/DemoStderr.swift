import Darwin
import Foundation

/// Sends the demo's stderr to /dev/null when a UI test asks for it (`FEEDBACKDEMO_DISCARD_STDERR=1`, set by
/// `XCUIApplication.demo()`).
///
/// XCTest launches the app with `OS_ACTIVITY_DT_MODE` set, and the unified log copies every line to stderr whenever
/// that variable exists, whatever its value. XCTest's own in-app query logging adds 1-4 MB per test. On hosted runners
/// stderr is a pseudo-terminal drained slowly, so the main thread blocked in `writev` for seconds in the middle of a
/// query, and queries timed out (#58). Writes to /dev/null never block; the unified log still records every line.
enum DemoStderr {
    static func discardIfRequested() {
        guard ProcessInfo.processInfo.environment["FEEDBACKDEMO_DISCARD_STDERR"] == "1" else { return }
        let null = open("/dev/null", O_WRONLY)
        guard null >= 0 else { return }
        dup2(null, STDERR_FILENO)
        close(null)
    }
}
