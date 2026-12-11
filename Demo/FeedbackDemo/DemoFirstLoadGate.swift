import CoreFoundation
import Foundation
import os

/// Keeps the delayed first list read in flight until a UI test has seen the loading state (`-DemoHoldFirstLoad`).
/// A fixed delay raced XCUITest: after a tap it waits for the app to idle, then polls once a second, so it often first
/// looked after the fetch had landed. The test now releases the read with a Darwin notification, which reaches the app
/// from the test runner in the same Simulator or Mac session.
final class DemoFirstLoadGate: Sendable {
    /// The test names its own notification for each launch, so a run on the same Mac cannot release another launch.
    static let releaseNotificationKey = "FEEDBACKDEMO_FIRST_LOAD_RELEASE"
    static let shared = DemoFirstLoadGate()

    private struct State {
        var isOpen = false
        var waiters: [CheckedContinuation<Void, Never>] = []
    }

    private let state = OSAllocatedUnfairLock(initialState: State())

    private init() {
        CFNotificationCenterAddObserver(
            CFNotificationCenterGetDarwinNotifyCenter(),
            nil,
            { _, _, _, _, _ in DemoFirstLoadGate.shared.open() },
            (ProcessInfo.processInfo.environment[Self.releaseNotificationKey]
                ?? "com.jaigovindani.feedbackkit.demo.release-first-load") as CFString,
            nil,
            .deliverImmediately
        )
    }

    /// Returns once the release notification has arrived, at once if it already has.
    func wait() async {
        await withCheckedContinuation { continuation in
            let isOpen = state.withLock { state in
                if !state.isOpen {
                    state.waiters.append(continuation)
                }
                return state.isOpen
            }
            if isOpen {
                continuation.resume()
            }
        }
    }

    private func open() {
        let waiters = state.withLock { state in
            state.isOpen = true
            let waiters = state.waiters
            state.waiters = []
            return waiters
        }
        for waiter in waiters {
            waiter.resume()
        }
    }
}
