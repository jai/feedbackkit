import XCTest

extension XCUIElement {
    /// Atomically reads the element's current frame via `snapshot()`, returning `nil` if the element is absent or
    /// vanishes mid-poll instead of failing the test with an `exists`-then-`frame` TOCTOU snapshot error.
    @MainActor
    var snapshotFrame: CGRect? {
        (try? snapshot())?.frame
    }
}
