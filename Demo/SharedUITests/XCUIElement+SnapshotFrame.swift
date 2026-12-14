import XCTest

extension XCUIElement {
    /// Atomically reads the element's current frame via `snapshot()`, returning `nil` if the element is absent or
    /// vanishes mid-poll instead of failing the test with an `exists`-then-`frame` TOCTOU snapshot error.
    @MainActor
    var snapshotFrame: CGRect? {
        (try? snapshot())?.frame
    }

    /// Waits for two consecutive, nearly identical frames of a visible, hittable element.
    @MainActor
    func waitForStableFrame(timeout: TimeInterval) async -> Bool {
        var previous: CGRect?
        return await waitForUICondition(timeout: timeout) {
            guard let current = self.snapshotFrame, !current.isEmpty, self.isHittable else {
                previous = nil
                return false
            }
            defer { previous = current }
            guard let previous else { return false }
            return abs(current.minX - previous.minX) < 0.5
                && abs(current.minY - previous.minY) < 0.5
                && abs(current.width - previous.width) < 0.5
                && abs(current.height - previous.height) < 0.5
        }
    }
}

/// Evaluates the UI condition on the main actor through XCTest's asynchronous expectation waiter.
@MainActor
func waitForUICondition(timeout: TimeInterval, until condition: @escaping @MainActor () -> Bool) async -> Bool {
    let predicate = NSPredicate { _, _ in MainActor.assumeIsolated { condition() } }
    let expectation = XCTNSPredicateExpectation(predicate: predicate, object: nil)
    return await XCTWaiter.fulfillment(of: [expectation], timeout: timeout) == .completed
}
